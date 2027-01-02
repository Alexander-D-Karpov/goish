package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

// ChatAction is one change that Codex understood from a message.
type ChatAction struct {
	Repository string           `json:"repository"`
	Visibility string           `json:"visibility"`
	RemoteID   int64            `json:"remote_id,omitempty"`
	HookStatus string           `json:"hook_status,omitempty"`
	Assignee   string           `json:"assignee"`
	AddMember  bool             `json:"add_member,omitempty"`
	PersonID   *uuid.UUID       `json:"person_id,omitempty"`
	Kind       string           `json:"kind"`
	Project    string           `json:"project"`
	Issue      string           `json:"issue"`
	Type       string           `json:"type"`
	Title      string           `json:"title"`
	Body       string           `json:"body"`
	Priority   string           `json:"priority"`
	Severity   string           `json:"severity"`
	Group      string           `json:"group"`
	DueOn      string           `json:"due_on"`
	Labels     []string         `json:"labels"`
	NewLabel   string           `json:"new_label"`
	Checklist  []string         `json:"checklist"`
	Relation   string           `json:"relation"`
	Target     string           `json:"target"`
	Estimate   *domain.Estimate `json:"estimate"`
	Tree       []TreeNode       `json:"tree"`
	Decisions  []string         `json:"decisions"`

	Children []string `json:"children,omitempty"`
	Careful  bool     `json:"careful,omitempty"`
	State    string   `json:"state,omitempty"`
	Result   string   `json:"result,omitempty"`
	Error    string   `json:"error,omitempty"`
}

type ChatReply struct {
	Reply   string       `json:"reply"`
	Actions []ChatAction `json:"actions"`
	Memory  []Lesson     `json:"memory"`
}

type ChatMessage struct {
	Images        []string     `json:"images,omitempty"`
	ID            uuid.UUID    `json:"id"`
	Role          string       `json:"role"`
	Text          string       `json:"text"`
	Actions       []ChatAction `json:"actions"`
	State         string       `json:"state"`
	Error         string       `json:"error,omitempty"`
	CreatedAt     time.Time    `json:"created_at"`
	Learned       []Learned    `json:"memory"`
	QueuePosition int          `json:"queue_position,omitempty"`
}

func chatMessage(m db.ChatMessage) ChatMessage {
	return ChatMessage{
		ID: m.ID, Role: m.Role, Text: m.Text, Actions: decode[[]ChatAction](m.Actions),
		State: m.State, Error: m.Error, CreatedAt: m.CreatedAt, Learned: decode[[]Learned](m.Memories),
	}
}

func (s *Service) mayChat(a *Actor) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	if !a.User.CanChat && !a.User.IsAdmin {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Service) Threads(ctx context.Context, a *Actor, agent bool) ([]db.ChatThread, error) {
	if err := s.mayChat(a); err != nil {
		return nil, err
	}
	t, err := s.q.ListThreads(ctx, a.User.ID, agent)
	return t, translate(err)
}

func (s *Service) Thread(ctx context.Context, a *Actor, id uuid.UUID) (db.ChatThread, []ChatMessage, error) {
	if err := s.mayChat(a); err != nil {
		return db.ChatThread{}, nil, err
	}
	t, err := s.q.GetThread(ctx, id, a.User.ID)
	if err != nil {
		return t, nil, translate(err)
	}
	rows, err := s.q.ListMessages(ctx, id)
	if err != nil {
		return t, nil, translate(err)
	}
	out := make([]ChatMessage, len(rows))
	pending := 0
	for n, m := range rows {
		out[n] = chatMessage(m)
		if m.State == "waiting" {
			out[n].QueuePosition = pending
			pending++
		}
	}
	if err := s.chatAttachments(ctx, id, out); err != nil {
		return t, nil, err
	}
	return t, out, s.refreshLearned(ctx, out)
}

// refreshLearned shows entries as they are now, not as they were when the answer came.
func (s *Service) refreshLearned(ctx context.Context, messages []ChatMessage) error {
	at := map[uuid.UUID][]*Learned{}
	var ids []uuid.UUID
	for _, m := range messages {
		for n := range m.Learned {
			l := &m.Learned[n]
			ids, at[l.ID] = append(ids, l.ID), append(at[l.ID], l)
			l.State = "erased"
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := many[struct {
		ID    uuid.UUID
		State string
	}](ctx, s.pool, `select id, state from memories where id = any ($1)`, ids)
	for _, r := range rows {
		for _, l := range at[r.ID] {
			l.State = r.State
		}
	}
	return err
}

type ChatInput struct {
	Images []string   `json:"images,omitempty"`
	Thread *uuid.UUID `json:"thread_id,omitempty"`
	Text   string     `json:"text"`
}

type ChatSent struct {
	Thread uuid.UUID `json:"thread_id"`
	Reply  uuid.UUID `json:"reply_id"`
}

// Say stores the message and queues the answer, so a closed page loses nothing.
func (s *Service) Say(ctx context.Context, a *Actor, in ChatInput) (ChatSent, error) {
	return run(ctx, s, a, "chat", in, func(tx *Tx) (ChatSent, error) {
		if err := s.mayChat(a); err != nil {
			return ChatSent{}, err
		}
		text, err := domain.Text("text", strings.TrimSpace(in.Text), commentLimit)
		images, imageErr := readChatImages(in.Images)
		if imageErr != nil {
			return ChatSent{}, imageErr
		}
		if err != nil || (text == "" && len(images) == 0) {
			return ChatSent{}, cmpErr(err, domain.Invalid("text", "Write a message"))
		}
		if text == "" {
			text = "📷"
		}
		var t db.ChatThread
		if in.Thread != nil {
			if t, err = tx.LockThread(ctx, *in.Thread, a.User.ID); err != nil {
				return ChatSent{}, err
			}
			if t.IdeaVersion > 0 {
				if t.IdeaID == nil {
					return ChatSent{}, domain.ErrNotFound
				}
				if _, err = tx.lockIdea(ctx, *t.IdeaID, t.IdeaVersion); err != nil {
					return ChatSent{}, err
				}
			}
		} else if t, err = tx.AddThread(ctx, a.User.ID, domain.Shorten(text, 80)); err != nil {
			return ChatSent{}, err
		}
		return tx.queueChat(ctx, t.ID, text, images...)
	})
}

func (tx *Tx) queueChat(ctx context.Context, thread uuid.UUID, text string, images ...db.ChatImage) (ChatSent, error) {
	userMsg, err := tx.AddMessage(ctx, thread, "user", text, "done")
	if err != nil {
		return ChatSent{}, err
	}
	for _, i := range images {
		if _, err = tx.Exec(ctx, "insert into chat_images(message_id,position,mime,data) values($1,$2,$3,$4)", userMsg.ID, i.Position, i.Mime, i.Data); err != nil {
			return ChatSent{}, err
		}
	}
	m, err := tx.AddMessage(ctx, thread, "codex", "", "waiting")
	if err != nil {
		return ChatSent{}, err
	}
	if err := tx.TouchThread(ctx, thread); err != nil {
		return ChatSent{}, err
	}
	first, err := tx.FirstWaiting(ctx, thread)
	if err != nil {
		return ChatSent{}, err
	}
	if first == m.ID {
		if err := tx.scheduleChat(ctx, m.ID); err != nil {
			return ChatSent{}, err
		}
	}
	return ChatSent{thread, m.ID}, tx.chatEvent(ctx, tx.actor.User.ID, m)
}

func (tx *Tx) scheduleChat(ctx context.Context, id uuid.UUID) error {
	return tx.enqueue(ctx, JobChat, id.String(), map[string]any{"message": id}, 2)
}

func (s *Service) DeleteThread(ctx context.Context, a *Actor, id uuid.UUID) error {
	if err := s.mayChat(a); err != nil {
		return err
	}
	n, err := s.q.DeleteThread(ctx, id, a.User.ID)
	if n == 0 {
		return cmpErr(translate(err), domain.ErrNotFound)
	}
	return nil
}

func (s *Service) Message(ctx context.Context, a *Actor, id uuid.UUID) (ChatMessage, error) {
	if err := s.mayChat(a); err != nil {
		return ChatMessage{}, err
	}
	m, err := s.q.GetMessage(ctx, id)
	if err != nil || m.UserID != a.User.ID {
		return ChatMessage{}, domain.ErrNotFound
	}
	out := chatMessage(m.ChatMessage)
	out.QueuePosition = int(m.QueuePosition)
	return out, nil
}

type ChatTask struct {
	Images    []string
	Requested bool
	People    []ChatPerson
	Planning  bool
	Message   db.ChatMessage
	User      db.User
	History   []ChatMessage
	Actor     *Actor
	Places    []AgentPlace
	Last      string
	Settings  CodexSettings
}

const chatClient = "Codex chat"

// StartChat collects only projects whose owner allowed Codex and that the author may change.
func (s *Service) StartChat(ctx context.Context, id uuid.UUID) (ChatTask, error) {
	var t ChatTask
	m, err := s.q.GetMessage(ctx, id)
	if err != nil {
		return t, translate(err)
	}
	if m.QueuePosition > 0 {
		return t, domain.Conflict("queued", "In queue")
	}
	t.Message = m.ChatMessage
	t.Planning = m.IdeaVersion > 0
	if t.User, err = s.q.GetUser(ctx, m.UserID); err != nil {
		return t, translate(err)
	}
	if t.Settings, err = s.CodexSettings(ctx); err != nil {
		return t, err
	}
	// Later prompts may already be in the same thread when the worker starts.
	rows, err := s.q.ChatHistory(ctx, id)
	if err != nil {
		return t, translate(err)
	}
	if len(rows) > 0 {
		t.Images, err = s.chatInputs(ctx, rows[0].ID)
		if err != nil {
			return t, err
		}
	}
	slices.Reverse(rows)
	for _, r := range rows {
		t.History = append(t.History, chatMessage(r))
		if r.Role == "user" {
			t.Last = r.Text
		}
	}
	if req, err := requestByReply(ctx, s.pool, id); err == nil {
		return s.startRequested(ctx, t, req)
	} else if !missing(err) {
		return t, err
	}
	found, _ := s.pool.Query(ctx, `select p.id from projects p join analysis_policies a on a.project_id = p.id and a.mode <> 'off' left join members m on m.project_id = p.id and m.user_id = $1
		where p.archived_at is null and (p.owner_id = $1 or m.role in ('member', 'maintainer')) order by p.key limit 50`, t.User.ID)
	ids, err := pgx.CollectRows(found, pgx.RowTo[uuid.UUID])
	if err != nil {
		return t, translate(err)
	}
	t.Actor = chatActor(t.User)
	t.Places, err = s.Places(ctx, t.Actor, ids)
	if err == nil && !t.Planning {
		t.People, err = s.chatPeople(ctx, t)
	}
	return t, err
}

func chatActor(u db.User) *Actor {
	return &Actor{User: &u, Source: domain.SourceHuman, Client: chatClient, AuthAt: time.Now()}
}

// FinishChat stores the answer and creates flat issues at once when the administrator allowed it.
func (s *Service) FinishChat(ctx context.Context, t ChatTask, reply ChatReply, in, out int32) error {
	if t.Requested {
		return s.finishRequested(ctx, t, reply, in, out)
	}
	if t.Planning {
		reply.Memory = nil
	}
	learned, err := s.learnFromChat(ctx, t, reply.Memory)
	if err != nil {
		return err
	}
	for n := range reply.Actions {
		act := &reply.Actions[n]
		act.State = "offered"
		if !t.Planning && !act.AddMember && t.Settings.ChatDirect && act.Kind == "create_issue" && !act.Careful {
			s.runAction(ctx, t.User, act)
		}
	}
	return s.completeChat(ctx, t.User.ID, t.Message, db.FinishMessageParams{ID: t.Message.ID, Text: reply.Reply, Actions: raw(reply.Actions), State: "done", TokensIn: in, TokensOut: out}, learned)
}

// learnFromChat remembers decisions that the person has just written, each in its own project.
func (s *Service) learnFromChat(ctx context.Context, t ChatTask, lessons []Lesson) ([]Learned, error) {
	var out []Learned
	said := LearnText{AuthorID: t.User.ID, At: s.now()}
	for _, m := range t.History {
		if m.Role == "user" {
			said.Text += m.Text + "\n"
		}
	}
	err := s.tx(ctx, t.Actor, func(tx *Tx) error {
		out = nil
		for _, l := range lessons {
			n := slices.IndexFunc(t.Places, func(p AgentPlace) bool { return strings.EqualFold(p.Key, l.Project) && p.Memory != "off" })
			if n < 0 {
				continue
			}
			if _, err := tx.require(ctx, t.Places[n].ID, WriteMemory); err != nil {
				continue
			}
			done, err := tx.learn(ctx, t.Places[n].ID, t.Places[n].Memory, l, said)
			if err != nil {
				return err
			}
			if done != nil {
				out = append(out, *done)
			}
		}
		return nil
	})
	return out, err
}

func (s *Service) FailChat(ctx context.Context, id uuid.UUID, reason string) error {
	m, err := s.q.GetMessage(ctx, id)
	if err != nil {
		return translate(err)
	}
	return s.completeChat(ctx, m.UserID, m.ChatMessage, db.FinishMessageParams{ID: id, Actions: raw([]ChatAction{}), State: "failed", Error: reason}, nil)
}

// Say and completion take the same thread lock. Only the head has a job, and
// closing it and scheduling its successor commit together, even on failure.
func (s *Service) completeChat(ctx context.Context, user uuid.UUID, m db.ChatMessage, result db.FinishMessageParams, learned []Learned) error {
	return s.tx(ctx, nil, func(tx *Tx) error {
		if _, err := tx.LockThread(ctx, m.ThreadID, user); err != nil {
			return err
		}
		first, err := tx.FirstWaiting(ctx, m.ThreadID)
		if missing(err) || (err == nil && first != m.ID) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = tx.FinishMessage(ctx, result); err != nil {
			return err
		}
		if len(learned) > 0 {
			if err = tx.SetMessageMemories(ctx, m.ID, raw(learned)); err != nil {
				return err
			}
		}
		next, err := tx.FirstWaiting(ctx, m.ThreadID)
		if err == nil {
			if err = tx.scheduleChat(ctx, next); err != nil {
				return err
			}
		} else if !missing(err) {
			return err
		}
		return tx.chatEvent(ctx, user, m)
	})
}

func (tx *Tx) chatEvent(ctx context.Context, user uuid.UUID, m db.ChatMessage) error {
	_, err := tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "chat", UserID: &user, ActorID: &user, Data: raw(map[string]any{"thread": m.ThreadID, "message": m.ID})})
	return translate(err)
}

func (s *Service) runAction(ctx context.Context, u db.User, act *ChatAction) {
	key, err := s.performAction(ctx, chatActor(u), *act)
	act.State, act.Result, act.Error = "done", key, ""
	if err != nil {
		act.State, act.Error = "failed", domain.AsError(err).Error()
	}
}

func (s *Service) performAction(ctx context.Context, a *Actor, act ChatAction) (string, error) {
	project := strings.ToUpper(act.Project)
	switch act.Kind {
	case "create_issue":
		var key string
		err := s.tx(ctx, a, func(tx *Tx) error {
			var err error
			key, err = tx.createFromChat(ctx, act)
			return err
		})
		return key, err
	case "create_tree":
		var refs []IssueRef
		err := s.tx(ctx, a, func(tx *Tx) error {
			p, err := tx.GetProjectByKey(ctx, project)
			if err != nil {
				return err
			}
			x, err := tx.require(ctx, p.ID, EditIssue)
			if err != nil {
				return err
			}
			if refs, err = tx.applyTree(ctx, x, act.Tree); err != nil {
				return err
			}
			return tx.UseMemories(ctx, refs[0].ID, parseIDs(act.Decisions))
		})
		if err != nil {
			return "", err
		}
		return refs[0].Key, nil
	case "update_issue":
		c, err := s.Card(ctx, a, act.Issue)
		if err != nil {
			return "", err
		}
		in := UpdateIssue{Version: c.Version}
		if act.Assignee != "" {
			if act.AddMember || c.Project != act.Project {
				return "", domain.ErrForbidden
			}
			in.Assignee = domain.Some(act.Assignee)
		}
		if act.Title != "" {
			in.Title = &act.Title
		}
		if act.DueOn != "" {
			in.DueOn = domain.Some(act.DueOn)
		}
		r, err := s.UpdateIssue(ctx, a, act.Issue, in)
		if err == nil && act.Priority != "" {
			r, err = s.SetPriority(ctx, a, act.Issue, SetPriority{Version: r.Version, Priority: act.Priority})
		}
		if err == nil && act.Group != "" {
			_, err = s.Move(ctx, a, act.Issue, Move{Version: r.Version, Group: act.Group})
		}
		return c.Key(), err
	case "comment":
		r, err := s.AddComment(ctx, a, act.Issue, AddComment{Body: act.Body})
		return r.Issue, err
	case "link":
		_, err := s.AddLink(ctx, a, act.Issue, LinkInput{Kind: act.Relation, Target: act.Target})
		return act.Issue, err
	}
	return "", domain.Invalid("kind", "Unknown action")
}

func parseIDs(in []string) []uuid.UUID {
	var out []uuid.UUID
	for _, v := range in {
		if id, err := uuid.Parse(v); err == nil {
			out = append(out, id)
		}
	}
	return out
}

// ChatDecision applies, skips or takes back one action of an answer.
func (s *Service) ChatDecision(ctx context.Context, a *Actor, id uuid.UUID, index int, decision string) (ChatMessage, error) {
	if err := s.mayChat(a); err != nil {
		return ChatMessage{}, err
	}
	row, err := s.q.GetMessage(ctx, id)
	if err != nil || row.UserID != a.User.ID || row.IdeaVersion > 0 {
		return ChatMessage{}, domain.ErrNotFound
	}
	m, err := s.Message(ctx, a, id)
	if err != nil {
		return m, err
	}
	if index < 0 || index >= len(m.Actions) {
		return m, domain.ErrNotFound
	}
	want := map[string]string{"apply": "offered", "skip": "offered", "undo": "done"}[decision]
	if want == "" {
		return m, domain.Invalid("decision", "Unknown action")
	}
	if req, e := requestByReply(ctx, s.pool, id); e == nil && decision == "apply" {
		return s.approveRequested(ctx, a, req, index)
	} else if e != nil && !missing(e) {
		return m, e
	}
	claimed := false
	err = s.tx(ctx, a, func(tx *Tx) error {
		row, err := tx.LockMessage(ctx, id)
		if err != nil {
			return err
		}
		m = chatMessage(row)
		if m.Actions[index].State != want && !(decision == "apply" && m.Actions[index].State == "failed") {
			return nil
		}
		claimed = true
		m.Actions[index].State = "running"
		return tx.SetActions(ctx, id, raw(m.Actions))
	})
	if err != nil || !claimed {
		return m, err
	}
	act := &m.Actions[index]
	switch decision {
	case "apply":
		if act.Kind == "create_project" {
			act.State, act.Error = "done", ""
			if err := s.confirmChatProject(ctx, a, act); err != nil {
				act.State, act.Error = "failed", domain.AsError(err).Error()
			}
		} else {
			s.runAction(ctx, *a.User, act)
		}
	case "skip":
		act.State = "skipped"
	case "undo":
		if err := s.undoAction(ctx, a, *act); err != nil {
			act.State, act.Error = "done", domain.AsError(err).Error()
		} else {
			act.State = "undone"
		}
	}
	return m, translate(s.q.SetActions(ctx, id, raw(m.Actions)))
}

// undoAction closes what the chat created; numbers and history stay.
func (s *Service) undoAction(ctx context.Context, a *Actor, act ChatAction) error {
	if act.Kind != "create_issue" {
		return domain.Conflict("no_undo", "This change can only be reverted by hand")
	}
	c, err := s.Card(ctx, a, act.Result)
	if err != nil {
		return err
	}
	if c.ClosedAt != nil {
		return nil
	}
	_, err = s.Move(ctx, a, act.Result, Move{Version: c.Version, Group: domain.GroupDone, Resolution: "declined", Note: "Created by mistake", Confirm: true})
	return err
}
