package service

import (
	"context"
	"crypto/sha256"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type SubmitReport struct {
	Text    string            `json:"text"`
	Type    string            `json:"type,omitempty"`
	Fields  map[string]string `json:"fields,omitempty"`
	Files   []uuid.UUID       `json:"files,omitempty"`
	Website string            `json:"website,omitempty" jsonschema:"leave empty"`
}

type Receipt struct {
	Key           string     `json:"key,omitempty"`
	URL           string     `json:"url,omitempty"`
	Intake        string     `json:"intake_state"`
	AnalysisState string     `json:"analysis_state,omitempty"`
	Version       int64      `json:"version,omitempty"`
	Held          *uuid.UUID `json:"held_receipt,omitempty"`
	ProjectID     uuid.UUID  `json:"project_id"`
}

func (s *Service) SubmitReport(ctx context.Context, a *Actor, key string, in SubmitReport) (Receipt, error) {
	return run(ctx, s, a, "submit_report", in, func(tx *Tx) (Receipt, error) {
		p, err := tx.GetProjectByKey(ctx, key)
		if err != nil {
			return Receipt{}, err
		}
		x, err := tx.require(ctx, p.ID, Report)
		if err != nil {
			return Receipt{}, err
		}
		if err := in.validate(); err != nil {
			return Receipt{}, err
		}
		reason, err := tx.suspicion(ctx, x, in)
		if err != nil {
			return Receipt{}, err
		}
		if reason != "" {
			s.Hooks.Abuse(a.channel(), reason)
			h, err := tx.Hold(ctx, db.HoldParams{ProjectID: p.ID, UserID: a.User.ID, Text: in.Text, Payload: raw(in), Channel: a.channel(), Reason: reason})
			return Receipt{Intake: "held", Held: &h.ID, ProjectID: p.ID}, err
		}
		i, err := tx.report(ctx, x, in)
		return tx.receipt(x.Project, i), err
	})
}

func (tx *Tx) receipt(p db.Project, i db.Issue) Receipt {
	ref := tx.s.issueRef(p, i)
	return Receipt{Key: ref.Key, URL: ref.URL, Intake: i.Intake, AnalysisState: i.AnalysisState, Version: i.Version, ProjectID: p.ID}
}

func (in *SubmitReport) validate() error {
	in.Text = strings.TrimSpace(strings.ReplaceAll(in.Text, "\r\n", "\n"))
	if n := utf8.RuneCountInString(in.Text); n < 1 || n > 2000 || !utf8.ValidString(in.Text) || strings.ContainsRune(in.Text, 0) {
		return domain.Invalid("text", "Describe the problem in 1 to 2,000 characters")
	}
	if in.Type != "" && !domain.In([]string{"bug", "feature", "improvement"}, in.Type) {
		return domain.Invalid("type", "Choose a type from the list")
	}
	size := 0
	for name, v := range in.Fields {
		if strings.TrimSpace(v) == "" {
			delete(in.Fields, name)
		}
		size += len(name) + len(v)
	}
	if len(in.Fields) > 10 || size > 32<<10 {
		return domain.Invalid("fields", "The details are longer than %d KB", 32)
	}
	return nil
}

var urlPattern = regexp.MustCompile(`(?i)https?://|www\.`)

// suspicion returns why a report from an outsider needs a moderator, or nothing.
func (tx *Tx) suspicion(ctx context.Context, x Access, in SubmitReport) (string, error) {
	if x.Member || tx.actor.User.IsAdmin {
		return "", nil
	}
	u := tx.actor.User
	n, err := tx.RecentReports(ctx, u.ID)
	if err != nil {
		return "", err
	}
	if int(n) >= tx.s.opt.ReportLimit {
		tx.s.Hooks.Abuse(tx.actor.channel(), "rate")
		return "", domain.ErrRateLimited.With(map[string]any{"retry_after": 600})
	}
	if in.Website != "" {
		return "trap", nil
	}
	again, err := tx.SameText(ctx, u.ID, in.Text)
	if err != nil {
		return "", err
	}
	if again > 0 {
		return "repeated", nil
	}
	elsewhere, err := tx.TextElsewhere(ctx, in.Text, u.ID)
	if err != nil {
		return "", err
	}
	if elsewhere >= 2 {
		return "copied", nil
	}
	fresh := tx.s.now().Sub(u.CreatedAt) < 72*time.Hour
	if links := len(urlPattern.FindAllString(in.Text, -1)); links > 4 || (fresh && links > 1) {
		return "links", nil
	}
	return "", nil
}

func (tx *Tx) report(ctx context.Context, x Access, in SubmitReport) (db.Issue, error) {
	a := tx.actor
	number, err := tx.NextNumber(ctx, x.Project.ID)
	if err != nil {
		return db.Issue{}, err
	}
	typ := in.Type
	if typ == "" {
		typ = domain.TypeBug
	}
	templates, err := tx.ListTemplates(ctx, x.Project.ID)
	if err != nil {
		return db.Issue{}, err
	}
	var report []byte
	if len(in.Fields) > 0 {
		version := int32(0)
		for _, t := range templates {
			if t.Kind == typ {
				version = t.Version
			}
		}
		report = raw(map[string]any{"template_version": version, "kind": typ, "fields": in.Fields})
	}
	i, err := tx.Queries.CreateIssue(ctx, db.CreateIssueParams{ProjectID: x.Project.ID, Number: number, Type: typ, TypeGuess: in.Type == "", Title: headline(in.Text), Body: reportBody(in, templates, typ),
		SourceText: in.Text, Report: report, Intake: domain.IntakePending, Priority: "none", AuthorID: a.User.ID, Channel: a.channel(), AnalysisState: "skipped"})
	if err != nil {
		return i, err
	}
	i.Risk = looksRisky(in.Text)
	if err := tx.attach(ctx, in.Files, &i.ID, nil, nil); err != nil {
		return i, err
	}
	if in.Type != "" {
		if err := tx.mark(ctx, i, "type", "", ""); err != nil {
			return i, err
		}
	}
	if i.AnalysisState, err = tx.queueAnalysis(ctx, i, false); err != nil {
		return i, err
	}
	if i, err = tx.save(ctx, i); err != nil {
		return i, err
	}
	if err := tx.follow(ctx, i); err != nil {
		return i, err
	}
	if _, err := tx.syncRefs(ctx, x, i, nil, in.Text); err != nil {
		return i, err
	}
	return i, tx.record(ctx, i, "reported", nil)
}

func reportBody(in SubmitReport, templates []db.ReportTemplate, typ string) string {
	var b strings.Builder
	b.WriteString(in.Text)
	seen := map[string]bool{}
	section := func(name string) {
		if v := strings.TrimSpace(in.Fields[name]); v != "" && !seen[name] {
			seen[name] = true
			b.WriteString("\n\n## " + strings.TrimSpace(strings.ReplaceAll(name, "\n", " ")) + "\n\n" + v)
		}
	}
	for _, t := range templates {
		if t.Kind == typ {
			for _, f := range decode[[]TemplateField](t.Fields) {
				section(f.Name)
			}
		}
	}
	for name := range in.Fields {
		section(name)
	}
	return b.String()
}

var risky = regexp.MustCompile(`(?i)(data loss|lost (all )?(my )?(data|files|work)|deleted (all|my)|corrupt|потер\S* (данн|файл|работ)|пропал\S* (данн|файл|все)|удалил\S* (вс|мо)|повре(дил|жд))`)

func looksRisky(text string) bool { return risky.MatchString(text) }

type TriageInput struct {
	Action     string      `json:"action" jsonschema:"accept, ask, duplicate, decline, return, hide or restore"`
	Version    int64       `json:"version"`
	Note       string      `json:"note,omitempty" jsonschema:"question, explanation or reason"`
	Target     string      `json:"duplicate_of,omitempty"`
	StatusID   *uuid.UUID  `json:"status_id,omitempty"`
	Group      string      `json:"group,omitempty"`
	Assignee   string      `json:"assignee,omitempty"`
	Priority   string      `json:"priority,omitempty"`
	Severity   string      `json:"severity,omitempty"`
	Labels     []uuid.UUID `json:"labels,omitempty"`
	AddToPlan  bool        `json:"add_to_plan,omitempty"`
	Resolution string      `json:"resolution,omitempty"`
}

func (s *Service) TriageIssue(ctx context.Context, a *Actor, ref string, in TriageInput) (IssueRef, error) {
	return run(ctx, s, a, "triage_"+in.Action, in, func(tx *Tx) (IssueRef, error) {
		i, x, err := tx.lock(ctx, ref, Triage, in.Version)
		if err != nil {
			return IssueRef{}, err
		}
		i, err = tx.triage(ctx, x, i, in)
		return s.issueRef(x.Project, i), err
	})
}

func (tx *Tx) triage(ctx context.Context, x Access, i db.Issue, in TriageInput) (db.Issue, error) {
	decided := domain.Conflict("already_decided", "This report already has a decision")
	switch in.Action {
	case "accept":
		if i.Intake != domain.IntakePending {
			return i, decided
		}
		return tx.accept(ctx, x, i, in)
	case "ask":
		if i.Intake != domain.IntakePending {
			return i, decided
		}
		if strings.TrimSpace(in.Note) == "" {
			return i, domain.Invalid("note", "Write a question")
		}
		i.NeedsReply = true
		i, err := tx.save(ctx, i)
		if err != nil {
			return i, err
		}
		_, err = tx.comment(ctx, x, i, AddComment{Body: in.Note}, "question")
		return i, err
	case "duplicate", "decline":
		if i.Intake != domain.IntakePending {
			return i, decided
		}
		return tx.reject(ctx, x, i, in)
	case "return":
		if i.Intake == domain.IntakePending {
			return i, decided
		}
		i.Intake, i.StatusID, i.Resolution, i.ResolutionNote, i.ClosedAt, i.DuplicateOf, i.NeedsReply = domain.IntakePending, nil, nil, "", nil, nil, false
		i, err := tx.save(ctx, i)
		if err != nil {
			return i, err
		}
		return i, tx.record(ctx, i, "returned", nil)
	case "hide":
		if strings.TrimSpace(in.Note) == "" {
			return i, domain.Invalid("note", "Explain the decision")
		}
		i.HiddenAt = ptr(tx.s.now())
		i, err := tx.save(ctx, i)
		if err != nil {
			return i, err
		}
		if err := tx.ResolveComplaints(ctx, i.ID); err != nil {
			return i, err
		}
		// A hidden issue no longer passes the stream's visibility check.
		team, err := tx.Triagers(ctx, i.ProjectID)
		if err != nil {
			return i, err
		}
		if err := tx.refreshTriage(ctx, team); err != nil {
			return i, err
		}
		if err := tx.audit(ctx, "issue.hide", tx.s.issueRef(x.Project, i).Key, &x.Project.ID, map[string]any{"reason": in.Note}); err != nil {
			return i, err
		}
		return i, tx.record(ctx, i, "hidden", nil)
	case "restore":
		i.HiddenAt = nil
		i, err := tx.save(ctx, i)
		if err != nil {
			return i, err
		}
		if err := tx.audit(ctx, "issue.restore", tx.s.issueRef(x.Project, i).Key, &x.Project.ID, nil); err != nil {
			return i, err
		}
		return i, tx.record(ctx, i, "restored", nil)
	}
	return i, domain.Invalid("action", "Unknown action")
}

func (tx *Tx) accept(ctx context.Context, x Access, i db.Issue, in TriageInput) (db.Issue, error) {
	st, err := tx.status(ctx, i.ProjectID, in.StatusID, in.Group, domain.GroupBacklog)
	if err != nil {
		return i, err
	}
	if st.Grp == domain.GroupDone {
		return i, domain.Invalid("group", "Choose an active column")
	}
	if _, err := tx.LockStatuses(ctx, []uuid.UUID{st.ID}); err != nil {
		return i, err
	}
	if err := tx.checkLimit(ctx, st, 1, false); err != nil {
		return i, err
	}
	if in.Assignee != "" || i.AssigneeID == nil {
		if i.AssigneeID, err = tx.initialAssignee(ctx, x.Project, in.Assignee); err != nil {
			return i, err
		}
	}
	if in.Severity != "" {
		if i.Type != domain.TypeBug || !domain.In(domain.Severities, in.Severity) {
			return i, domain.Invalid("severity", "Only bugs have a severity")
		}
		i.Severity = &in.Severity
	}
	if in.Priority != "" && in.Priority != i.Priority {
		if err := x.check(PrioritizeIssue); err != nil {
			return i, err
		}
		if !domain.In(domain.Priorities, in.Priority) {
			return i, domain.Invalid("priority", "Choose a priority from the list")
		}
		if err := tx.mark(ctx, i, "priority", in.Note, i.Priority); err != nil {
			return i, err
		}
		i.Priority = in.Priority
	}
	if err := tx.setLabels(ctx, i, in.Labels); err != nil {
		return i, err
	}
	if i.Rank, err = tx.rankAt(ctx, st.ID, i.ID, nil); err != nil {
		return i, err
	}
	i.Intake, i.StatusID, i.NeedsReply, i.Risk = domain.IntakeAccepted, &st.ID, false, false
	if i, err = tx.save(ctx, i); err != nil {
		return i, err
	}
	if err := tx.follow(ctx, i); err != nil {
		return i, err
	}
	if in.AddToPlan {
		if err := tx.AddPlanItem(ctx, tx.actor.User.ID, i.ID); err != nil {
			return i, err
		}
		if _, err := tx.personalMove(ctx, i, st.Grp, Position{Edge: "first"}); err != nil {
			return i, err
		}
	}
	return i, tx.record(ctx, i, "accepted", map[string]any{"to": st.Name, "assignee": i.AssigneeID})
}

func (tx *Tx) reject(ctx context.Context, x Access, i db.Issue, in TriageInput) (db.Issue, error) {
	st, err := tx.DefaultStatus(ctx, i.ProjectID, domain.GroupDone)
	if err != nil {
		return i, err
	}
	resolution := "duplicate"
	if in.Action == "duplicate" {
		if err := tx.markDuplicate(ctx, &i, in.Target); err != nil {
			return i, err
		}
	} else {
		if resolution = in.Resolution; resolution == "" {
			resolution = "declined"
		}
		if resolution != "declined" && resolution != "cannot_reproduce" {
			return i, domain.Invalid("resolution", "Choose a result from the list")
		}
		if strings.TrimSpace(in.Note) == "" {
			return i, domain.Invalid("note", "Explain the decision")
		}
	}
	i.Intake, i.StatusID, i.Resolution, i.ResolutionNote, i.ClosedAt, i.NeedsReply = domain.IntakeRejected, &st.ID, &resolution, strings.TrimSpace(in.Note), ptr(tx.s.now()), false
	if i, err = tx.save(ctx, i); err != nil {
		return i, err
	}
	return i, tx.record(ctx, i, "rejected", map[string]any{"resolution": resolution, "note": i.ResolutionNote, "duplicate_of": i.DuplicateOf})
}

// DecideHeld approves a held report exactly once or rejects it.
func (s *Service) DecideHeld(ctx context.Context, a *Actor, id uuid.UUID, approve, block bool) (Receipt, error) {
	return run(ctx, s, a, "decide_held", []any{id, approve, block}, func(tx *Tx) (Receipt, error) {
		h, err := tx.LockHeld(ctx, id)
		if err != nil {
			return Receipt{}, err
		}
		x, err := tx.require(ctx, h.ProjectID, Triage)
		if err != nil {
			return Receipt{}, err
		}
		if h.State == "approved" && approve && h.IssueID != nil {
			i, err := tx.GetIssue(ctx, *h.IssueID)
			return tx.receipt(x.Project, i), err
		}
		if h.State != "held" {
			return Receipt{}, domain.Conflict("already_decided", "This report already has a decision")
		}
		author, err := tx.GetUser(ctx, h.UserID)
		if err != nil {
			return Receipt{}, err
		}
		if !approve {
			if block {
				if err := tx.AddBan(ctx, h.ProjectID, h.UserID, h.Reason); err != nil {
					return Receipt{}, err
				}
			}
			if err := tx.audit(ctx, "held.reject", author.Login, &h.ProjectID, map[string]any{"reason": h.Reason, "blocked": block}); err != nil {
				return Receipt{}, err
			}
			return Receipt{Intake: "rejected", ProjectID: h.ProjectID}, tx.Queries.DecideHeld(ctx, id, "rejected", nil, a.ID())
		}
		in := decode[SubmitReport](h.Payload)
		in.Text = h.Text
		moderator := tx.actor
		tx.actor = &Actor{User: &author, Source: h.Channel, Client: "moderated by " + a.User.Login, RequestID: a.RequestID}
		if h.Channel == "web" {
			tx.actor.Source = domain.SourceHuman
		}
		i, err := tx.report(ctx, x, in)
		tx.actor = moderator
		if err != nil {
			return Receipt{}, err
		}
		if err := tx.audit(ctx, "held.approve", author.Login, &h.ProjectID, map[string]any{"reason": h.Reason}); err != nil {
			return Receipt{}, err
		}
		return tx.receipt(x.Project, i), tx.Queries.DecideHeld(ctx, id, "approved", &i.ID, a.ID())
	})
}

type Complaint struct {
	Issue   string     `json:"issue"`
	Comment *uuid.UUID `json:"comment_id,omitempty"`
	Reason  string     `json:"reason"`
}

// Refresh the queue independently of notification preferences. Never put
// complaint details or a hidden issue identifier in the event.
func (tx *Tx) refreshTriage(ctx context.Context, team []uuid.UUID) error {
	for _, user := range team {
		if _, err := tx.AddOutbox(ctx, db.AddOutboxParams{Kind: "triage", UserID: &user, Data: []byte("{}")}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) Complain(ctx context.Context, a *Actor, in Complaint) error {
	_, err := run(ctx, s, a, "complain", in, func(tx *Tx) (bool, error) {
		i, _, err := tx.open(ctx, in.Issue, ReadIssues)
		if err != nil {
			return false, err
		}
		if in.Reason = strings.TrimSpace(in.Reason); in.Reason == "" || len(in.Reason) > 2000 {
			return false, domain.Invalid("reason", "Explain the problem in a few words")
		}
		if in.Comment != nil {
			c, err := tx.GetComment(ctx, *in.Comment)
			if err != nil || c.IssueID != i.ID {
				return false, domain.ErrNotFound
			}
		}
		if err := tx.AddComplaint(ctx, i.ProjectID, i.ID, in.Comment, a.User.ID, in.Reason); err != nil {
			return false, err
		}
		team, err := tx.Triagers(ctx, i.ProjectID)
		if err != nil {
			return false, err
		}
		if err := tx.refreshTriage(ctx, team); err != nil {
			return false, err
		}
		return true, tx.notify(ctx, "complaint", team, &i, map[string]any{"reason": in.Reason})
	})
	return err
}

func (s *Service) HideComment(ctx context.Context, a *Actor, id uuid.UUID, hidden bool, reason string) error {
	_, err := run(ctx, s, a, "hide_comment", []any{id, hidden, reason}, func(tx *Tx) (bool, error) {
		c, err := tx.GetComment(ctx, id)
		if err != nil {
			return false, err
		}
		i, x, err := tx.open(ctx, c.IssueID.String(), Triage)
		if err != nil {
			return false, err
		}
		var at *time.Time
		if hidden {
			at = ptr(s.now())
		}
		if err := tx.Queries.HideComment(ctx, id, at); err != nil {
			return false, err
		}
		if err := tx.audit(ctx, "comment.hide", id.String(), &x.Project.ID, map[string]any{"hidden": hidden, "reason": reason}); err != nil {
			return false, err
		}
		return true, tx.record(ctx, i, "comment_hidden", map[string]any{"comment": id, "hidden": hidden})
	})
	return err
}

func sourceHash(i db.Issue, replies string) []byte {
	h := sha256.New()
	h.Write([]byte(i.SourceText + "\x00" + string(i.Report) + "\x00" + replies))
	return h.Sum(nil)
}

// headline takes the first line when it is short enough to be a title.
func headline(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if line = strings.TrimSpace(line); len([]rune(line)) >= 10 && len([]rune(line)) <= 200 {
		return line
	}
	return domain.Shorten(text, 200)
}
