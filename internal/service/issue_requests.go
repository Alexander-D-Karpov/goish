package service

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type RequestResult struct {
	State string `json:"state"`
	URL   string `json:"chat_url"`
	Issue string `json:"issue,omitempty"`
	Reply string `json:"reply,omitempty"`
	Error string `json:"error,omitempty"`
}

func IssueRequestScopes() []string {
	return []string{ScopeProjectsRead, ScopeIssuesRead, ScopeIssuesWrite, ScopeIssuesPriority, ScopeIssuesEstimate, ScopeAnalysisRun, ScopeMemoryRead}
}
func requestByReply(ctx context.Context, q db.DBTX, id uuid.UUID) (db.IssueRequest, error) {
	rows, _ := q.Query(ctx, "select * from issue_requests where reply_id=$1", id)
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[db.IssueRequest])
}

func (tx *Tx) allowRequest(ctx context.Context, id uuid.UUID) (Access, error) {
	a := tx.actor
	if a == nil || a.Grant == nil || a.User == nil || a.User.BlockedAt != nil || (!a.User.CanChat && !a.User.IsAdmin) || a.Source != domain.SourceMCP {
		return Access{}, domain.ErrForbidden
	}
	for _, sc := range IssueRequestScopes() {
		if !a.allows(sc, &id) {
			return Access{}, domain.ErrForbidden
		}
	}
	x, err := tx.require(ctx, id, RunAnalysis)
	if err != nil {
		return x, err
	}
	if !x.Member || !x.Can(EditIssue) || !x.Can(PrioritizeIssue) || !x.Can(EstimateIssue) || !x.Can(ReadMemory) {
		return x, domain.ErrForbidden
	}
	policy, err := tx.GetPolicy(ctx, id)
	if err != nil {
		return x, err
	}
	if policy.Mode == "off" {
		return x, domain.ErrForbidden
	}
	return x, nil
}

func (s *Service) RequestIssue(ctx context.Context, a *Actor, key, text string) (ChatSent, error) {
	if a.Key == uuid.Nil || a.Grant == nil {
		return ChatSent{}, domain.ErrForbidden
	}
	text, err := domain.Text("text", strings.TrimSpace(text), commentLimit)
	if err != nil || text == "" {
		return ChatSent{}, cmpErr(err, domain.Invalid("text", "Write a message"))
	}
	return run(ctx, s, a, "request_issue", []string{key, text}, func(tx *Tx) (ChatSent, error) {
		p, err := tx.GetProjectByKey(ctx, key)
		if err != nil {
			return ChatSent{}, err
		}
		if _, err = tx.allowRequest(ctx, p.ID); err != nil {
			return ChatSent{}, err
		}
		t, err := tx.AddThread(ctx, a.User.ID, domain.Shorten(text, 80))
		if err != nil {
			return ChatSent{}, err
		}
		sent, err := tx.queueChat(ctx, t.ID, text)
		if err != nil {
			return ChatSent{}, err
		}
		_, err = tx.Exec(ctx, `insert into issue_requests(reply_id,project_id,grant_id,client_ip,session_digest,owner_id,request_id) values($1,$2,$3,$4,$5,$6,$7)`, sent.Reply, p.ID, a.Grant.ID, a.IP, a.Grant.sessionDigest, a.User.ID, a.Key)
		return sent, err
	})
}

// Recheck the original grant and origin at worker start, at commit and on approval.
// Neither a worker nor an interactive confirmation may upgrade a restricted token.
func (tx *Tx) requestActor(ctx context.Context, r db.IssueRequest) (Access, error) {
	u, err := tx.GetUser(ctx, r.OwnerID)
	if err != nil {
		return Access{}, err
	}
	if r.SessionDigest == nil {
		rows, _ := tx.Query(ctx, `select * from api_tokens where id=$1 and user_id=$2 and kind='mcp' and revoked_at is null and expires_at>now() for share`, r.GrantID, r.OwnerID)
		tok, e := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[db.ApiToken])
		if e != nil {
			return Access{}, e
		}
		tx.actor, err = tokenIdentity(tok, u, r.ClientIp)
		if err != nil {
			return Access{}, err
		}
	} else {
		var client string
		g := &Grant{ID: r.GrantID}
		err = tx.QueryRow(ctx, `select c.name,g.projects,g.scopes from oauth_grants g join oauth_clients c on g.client_id=c.id join oauth_sessions os on os.request_id=g.id
 where g.id=$1 and g.user_id=$2 and g.revoked_at is null and g.expires_at>now()
 and os.active and os.kind='access' and os.expires_at>now() and sha256(convert_to(os.signature,'UTF8'))=$3 for share of g,os`, r.GrantID, r.OwnerID, r.SessionDigest).Scan(&client, &g.Projects, &g.Scopes)
		if err != nil {
			return Access{}, err
		}
		tx.actor = &Actor{User: &u, Grant: g, Source: domain.SourceMCP, Client: client, IP: r.ClientIp}
	}
	x, err := tx.allowRequest(ctx, r.ProjectID)
	if err != nil {
		return x, err
	}
	scopes := []string{}
	for _, sc := range AllScopes {
		if tx.actor.allows(sc, &r.ProjectID) {
			scopes = append(scopes, sc)
		}
	}
	tx.actor.Grant = &Grant{ID: r.GrantID, Projects: []uuid.UUID{r.ProjectID}, Scopes: scopes}
	return x, nil
}

func (s *Service) startRequested(ctx context.Context, t ChatTask, r db.IssueRequest) (ChatTask, error) {
	t.Requested = true
	err := s.tx(ctx, nil, func(tx *Tx) error {
		_, err := tx.requestActor(ctx, r)
		t.Actor = tx.actor
		return err
	})
	if err != nil {
		if missing(err) || domain.AsError(err).Code == domain.ErrForbidden.Code {
			t.Message.State = "failed"
			return t, s.FailChat(ctx, r.ReplyID, "Access denied")
		}
		return t, err
	}
	t.Places, err = s.Places(ctx, t.Actor, []uuid.UUID{r.ProjectID})
	if err == nil && !t.Actor.allows(ScopeAnalysisRead, &r.ProjectID) {
		for i := range t.Places {
			t.Places[i].Repository = nil
		}
	}
	if err == nil {
		t.People, err = s.chatPeople(ctx, t)
	}
	return t, err
}

func (tx *Tx) applyRequested(ctx context.Context, x Access, act *ChatAction) error {
	if act.Project != x.Project.Key || act.Kind != "create_issue" || act.AddMember || act.Group != "" && act.Group != "backlog" && act.Group != "todo" {
		return domain.ErrForbidden
	}
	if act.NewLabel != "" && !x.Can(Configure) {
		return domain.ErrForbidden
	}
	key, err := tx.createFromChat(ctx, *act)
	if err == nil {
		act.State, act.Result = "done", key
	}
	return err
}

func (s *Service) finishRequested(ctx context.Context, t ChatTask, reply ChatReply, in, out int32) error {
	err := s.tx(ctx, nil, func(tx *Tx) error {
		if _, err := tx.LockThread(ctx, t.Message.ThreadID, t.User.ID); err != nil {
			return err
		}
		m, err := tx.LockMessage(ctx, t.Message.ID)
		if err != nil || m.State != "waiting" {
			return err
		}
		req, err := requestByReply(ctx, tx, m.ID)
		if err != nil {
			return err
		}
		x, err := tx.requestActor(ctx, req)
		if err != nil {
			return err
		}
		if len(reply.Actions) > 1 {
			return domain.ErrForbidden
		}
		actions := append([]ChatAction{}, reply.Actions...)
		if len(actions) == 1 {
			act := &actions[0]
			if act.Project != x.Project.Key || act.Kind != "create_issue" || act.AddMember {
				return domain.ErrForbidden
			}
			act.State, act.Result, act.Error = "offered", "", ""
			if !act.Careful && t.Settings.ChatDirect {
				if err = tx.applyRequested(ctx, x, act); err != nil {
					return err
				}
			}
		}
		if err = tx.FinishMessage(ctx, db.FinishMessageParams{ID: m.ID, Text: reply.Reply, Actions: raw(actions), State: "done", TokensIn: in, TokensOut: out}); err != nil {
			return err
		}
		if next, e := tx.FirstWaiting(ctx, m.ThreadID); e == nil {
			if err = tx.scheduleChat(ctx, next); err != nil {
				return err
			}
		} else if !missing(e) {
			return e
		}
		return tx.chatEvent(ctx, t.User.ID, m)
	})
	if err != nil {
		return s.FailChat(ctx, t.Message.ID, domain.AsError(err).Error())
	}
	return nil
}
func (s *Service) approveRequested(ctx context.Context, a *Actor, r db.IssueRequest, index int) (ChatMessage, error) {
	var msg ChatMessage
	err := s.tx(ctx, nil, func(tx *Tx) error {
		row, err := tx.LockMessage(ctx, r.ReplyID)
		if err != nil {
			return err
		}
		msg = chatMessage(row)
		if a.User.ID != r.OwnerID || index != 0 || len(msg.Actions) != 1 {
			return domain.ErrNotFound
		}
		if msg.Actions[0].State != "offered" {
			return nil
		}
		x, err := tx.requestActor(ctx, r)
		if err != nil {
			return err
		}
		if err = tx.applyRequested(ctx, x, &msg.Actions[0]); err != nil {
			return err
		}
		if err = tx.SetActions(ctx, row.ID, raw(msg.Actions)); err != nil {
			return err
		}
		return tx.chatEvent(ctx, r.OwnerID, row)
	})
	return msg, err
}
func (s *Service) IssueRequest(ctx context.Context, a *Actor, id uuid.UUID) (RequestResult, error) {
	var result RequestResult
	if a.Grant == nil || a.User == nil {
		return result, domain.ErrForbidden
	}
	err := s.tx(ctx, a, func(tx *Tx) error {
		var project, reply uuid.UUID
		if err := tx.QueryRow(ctx, "select project_id,reply_id from issue_requests where grant_id=$1 and owner_id=$2 and request_id=$3", a.Grant.ID, a.User.ID, id).Scan(&project, &reply); err != nil {
			return err
		}
		if _, err := tx.allowRequest(ctx, project); err != nil {
			return err
		}
		m, err := tx.GetMessage(ctx, reply)
		if err != nil || m.UserID != a.User.ID {
			return domain.ErrNotFound
		}
		result = RequestResult{State: m.ChatMessage.State, URL: s.BaseURL() + "/codex/" + m.ChatMessage.ThreadID.String(), Reply: m.ChatMessage.Text, Error: m.ChatMessage.Error}
		if m.ChatMessage.State == "done" {
			result.State = "clarification"
			for _, act := range chatMessage(m.ChatMessage).Actions {
				switch act.State {
				case "offered":
					result.State = "confirmation"
				case "done":
					result.State, result.Issue = "created", act.Result
				default:
					result.State, result.Error = act.State, act.Error
				}
			}
		}
		return nil
	})
	return result, err
}
