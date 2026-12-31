package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/githost"
)

const JobRepository = "repository"

type RepositoryInput struct {
	URL      string    `json:"url"`
	Branch   string    `json:"branch,omitempty"`
	Main     bool      `json:"main,omitempty"`
	Audience *[]string `json:"audience,omitempty" jsonschema:"logins of members who may see a private repository"`
}

type RepositoryView struct {
	ID         uuid.UUID `json:"id"`
	Provider   string    `json:"provider"`
	Owner      string    `json:"owner"`
	Name       string    `json:"name"`
	URL        string    `json:"url"`
	Private    bool      `json:"private"`
	Verified   bool      `json:"verified"`
	Branch     string    `json:"branch"`
	Main       bool      `json:"main"`
	Audience   []string  `json:"audience,omitempty"`
	HasHook    bool      `json:"webhook"`
	HistoryGap bool      `json:"history_incomplete"`
	LastEvent  string    `json:"last_event,omitempty"`
	LastSeen   string    `json:"last_event_at,omitempty"`
	HookURL    string    `json:"webhook_url,omitempty"`
	HookSecret string    `json:"webhook_secret,omitempty"`
}

func (s *Service) repoURL(provider, owner, name string) string {
	base := s.opt.GiteaURL
	if provider == githost.GitHub {
		base = "https://github.com"
	}
	return base + "/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
}

func (s *Service) fileURL(r db.Repository, sha string, e domain.Evidence) string {
	path := "/src/commit/" + sha + "/"
	if r.Provider == githost.GitHub {
		path = "/blob/" + sha + "/"
	}
	return s.repoURL(r.Provider, r.Owner, r.Name) + path + (&url.URL{Path: e.Path}).EscapedPath() + fmt.Sprintf("#L%d-L%d", e.Start, e.End)
}

// parseRepository accepts only the two known hosts and a plain owner/name path.
func (s *Service) parseRepository(raw string) (provider, owner, name string, err error) {
	bad := domain.Invalid("url", "Use an address like %s/owner/name or https://github.com/owner/name", s.opt.GiteaURL)
	u, perr := url.Parse(strings.TrimSpace(raw))
	if perr != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Port() != "" {
		return "", "", "", bad
	}
	gitea, _ := url.Parse(s.opt.GiteaURL)
	switch {
	case strings.EqualFold(u.Host, "github.com"):
		provider = githost.GitHub
	case gitea != nil && gitea.Host != "" && strings.EqualFold(u.Host, gitea.Host):
		provider = githost.Gitea
	default:
		return "", "", "", bad
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 {
		return "", "", "", bad
	}
	owner, name = parts[0], strings.TrimSuffix(parts[1], ".git")
	valid := func(s string) bool {
		return s != "" && len(s) <= 100 && !strings.HasPrefix(s, ".") && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.") == ""
	}
	if !valid(owner) || !valid(name) {
		return "", "", "", bad
	}
	return provider, owner, name, nil
}

// connectRepository starts closed: the host answers later whether the repository is public.
func (tx *Tx) connectRepository(ctx context.Context, p db.Project, in RepositoryInput) (db.Repository, error) {
	provider, owner, name, err := tx.s.parseRepository(in.URL)
	if err != nil {
		return db.Repository{}, err
	}
	all, err := tx.Repositories(ctx, p.ID)
	if err != nil {
		return db.Repository{}, err
	}
	if len(all) >= 10 {
		return db.Repository{}, domain.Invalid("url", "A project can have up to 10 repositories")
	}
	main := in.Main || len(all) == 0
	if main {
		if err := tx.ClearMain(ctx, p.ID); err != nil {
			return db.Repository{}, err
		}
	}
	r, err := tx.AddRepository(ctx, db.AddRepositoryParams{ProjectID: p.ID, Provider: provider, Owner: owner, Name: name, Private: true, Branch: strings.TrimSpace(in.Branch), IsMain: main, Audience: []uuid.UUID{}})
	if err != nil {
		return r, err
	}
	return r, tx.enqueue(ctx, JobRepository, r.ID.String(), map[string]any{"repository": r.ID}, 5)
}

func (s *Service) repositoryView(ctx context.Context, r db.Repository, full bool) RepositoryView {
	v := RepositoryView{ID: r.ID, Provider: r.Provider, Owner: r.Owner, Name: r.Name, URL: s.repoURL(r.Provider, r.Owner, r.Name), Private: r.Private, Verified: r.RemoteID != 0, Branch: r.Branch, Main: r.IsMain,
		HasHook: len(r.HookSecret) > 0, HistoryGap: r.HistoryGap}
	if !full {
		return v
	}
	v.LastEvent, v.HookURL = r.LastEvent, s.opt.BaseURL+"/hooks/"+r.Provider+"/"+r.ID.String()
	if r.LastEventAt != nil {
		v.LastSeen = r.LastEventAt.UTC().Format("2006-01-02T15:04:05Z")
	}
	for _, id := range r.Audience {
		if u, err := s.q.GetUser(ctx, id); err == nil {
			v.Audience = append(v.Audience, u.Login)
		}
	}
	return v
}

func (s *Service) Repositories(ctx context.Context, a *Actor, key string) ([]RepositoryView, error) {
	x, err := s.Allowed(ctx, a, key, ReadProject)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.Repositories(ctx, x.Project.ID)
	out := []RepositoryView{}
	for _, r := range rows {
		if codeReader(a, x, r.Private, r.Audience) || x.Role == domain.RoleOwner {
			out = append(out, s.repositoryView(ctx, r, x.Role == domain.RoleOwner))
		}
	}
	return out, translate(err)
}

func (s *Service) ConnectRepository(ctx context.Context, a *Actor, key string, in RepositoryInput) (RepositoryView, error) {
	return run(ctx, s, a, "connect_repository", in, func(tx *Tx) (RepositoryView, error) {
		x, err := s.lockedProject(ctx, tx, key, Administer, -1)
		if err != nil {
			return RepositoryView{}, err
		}
		r, err := tx.connectRepository(ctx, x.Project, in)
		if err != nil {
			return RepositoryView{}, err
		}
		return s.repositoryView(ctx, r, true), tx.audit(ctx, "repository.connect", in.URL, &x.Project.ID, nil)
	})
}

func (tx *Tx) ownRepository(ctx context.Context, id uuid.UUID) (db.Repository, Access, error) {
	r, err := tx.GetRepository(ctx, id)
	if err != nil {
		return r, Access{}, err
	}
	x, err := tx.require(ctx, r.ProjectID, Administer)
	return r, x, err
}

func (s *Service) UpdateRepository(ctx context.Context, a *Actor, id uuid.UUID, in RepositoryInput) (RepositoryView, error) {
	return run(ctx, s, a, "update_repository", in, func(tx *Tx) (RepositoryView, error) {
		r, x, err := tx.ownRepository(ctx, id)
		if err != nil {
			return RepositoryView{}, err
		}
		if in.Main && !r.IsMain {
			if err := tx.ClearMain(ctx, r.ProjectID); err != nil {
				return RepositoryView{}, err
			}
			r.IsMain = true
		}
		if in.Audience != nil {
			r.Audience = []uuid.UUID{}
			for _, login := range *in.Audience {
				u, err := tx.GetUserByLogin(ctx, login)
				if err != nil {
					return RepositoryView{}, domain.Invalid("audience", "Choose members of this project")
				}
				if role, err := tx.ProjectRole(ctx, r.ProjectID, u.ID); err != nil || role == "" {
					return RepositoryView{}, domain.Invalid("audience", "Choose members of this project")
				}
				r.Audience = append(r.Audience, u.ID)
			}
		}
		if r, err = tx.SaveRepository(ctx, r.ID, strings.TrimSpace(in.Branch), r.Private, r.Audience, r.IsMain); err != nil {
			return RepositoryView{}, err
		}
		return s.repositoryView(ctx, r, true), tx.audit(ctx, "repository.update", r.Owner+"/"+r.Name, &x.Project.ID, nil)
	})
}

func (s *Service) RemoveRepository(ctx context.Context, a *Actor, id uuid.UUID) error {
	_, err := run(ctx, s, a, "remove_repository", id, func(tx *Tx) (bool, error) {
		r, x, err := tx.ownRepository(ctx, id)
		if err != nil {
			return false, err
		}
		if err := tx.DeleteRepository(ctx, id); err != nil {
			return false, err
		}
		return true, tx.audit(ctx, "repository.remove", r.Owner+"/"+r.Name, &x.Project.ID, nil)
	})
	return err
}

// hookSecret derives the webhook secret from a stored salt, so a database copy reveals nothing.
func (s *Service) hookSecret(r db.Repository) []byte {
	mac := hmac.New(sha256.New, s.opt.SecretKey)
	mac.Write(append([]byte("webhook\x00"+r.ID.String()+"\x00"), r.HookSecret...))
	return []byte(hex.EncodeToString(mac.Sum(nil)))
}

// RotateHook returns the webhook secret once.
func (s *Service) RotateHook(ctx context.Context, a *Actor, id uuid.UUID) (RepositoryView, error) {
	if err := a.interactive(true); err != nil {
		return RepositoryView{}, err
	}
	var v RepositoryView
	err := s.tx(ctx, a, func(tx *Tx) error {
		r, x, err := tx.ownRepository(ctx, id)
		if err != nil {
			return err
		}
		_, r.HookSecret = Secret("")
		if err := tx.SetHookSecret(ctx, id, r.HookSecret); err != nil {
			return err
		}
		v = s.repositoryView(ctx, r, true)
		v.HookSecret = string(s.hookSecret(r))
		return tx.audit(ctx, "repository.webhook", r.Owner+"/"+r.Name, &x.Project.ID, nil)
	})
	return v, err
}

// HookSecret gives the transport what it needs to check a signature.
func (s *Service) HookSecret(ctx context.Context, id uuid.UUID, provider string) (db.Repository, []byte, error) {
	r, err := s.q.GetRepository(ctx, id)
	if err != nil || r.Provider != provider || len(r.HookSecret) == 0 {
		return r, nil, domain.ErrNotFound
	}
	return r, s.hookSecret(r), nil
}

// RepositoryFacts stores what the host said about a repository.
func (s *Service) RepositoryFacts(ctx context.Context, id uuid.UUID, remote int64, private bool, branch string) error {
	_, err := s.pool.Exec(ctx, `update repositories set remote_id = $2, private = $3, branch = case when branch = '' then $4 else branch end where id = $1`, id, remote, private, branch)
	return translate(err)
}

type PullRules struct {
	Opened *uuid.UUID `json:"opened_status_id"`
	Merged *uuid.UUID `json:"merged_status_id"`
}

func (s *Service) SetPullRules(ctx context.Context, a *Actor, key string, in PullRules) error {
	_, err := run(ctx, s, a, "pull_rules", in, func(tx *Tx) (bool, error) {
		x, err := s.lockedProject(ctx, tx, key, Administer, -1)
		if err != nil {
			return false, err
		}
		for _, id := range []*uuid.UUID{in.Opened, in.Merged} {
			if id == nil {
				continue
			}
			if st, err := tx.GetStatus(ctx, *id); err != nil || st.ProjectID != x.Project.ID {
				return false, domain.Invalid("status_id", "Choose a column of this project")
			}
		}
		p, err := tx.Queries.SetPullRules(ctx, x.Project.ID, in.Opened, in.Merged)
		if err != nil {
			return false, err
		}
		return true, tx.projectEvent(ctx, "project", p)
	})
	return err
}

// GitEvent stores one delivery exactly once and links it to issues of the project.
func (s *Service) GitEvent(ctx context.Context, id uuid.UUID, e githost.Event) error {
	r, err := s.q.GetRepository(ctx, id)
	if err != nil {
		return translate(err)
	}
	if e.Remote == 0 || (r.RemoteID != 0 && r.RemoteID != e.Remote) {
		return domain.ErrForbidden
	}
	p, err := s.q.GetProject(ctx, r.ProjectID)
	if err != nil {
		return translate(err)
	}
	owner, err := s.q.GetUser(ctx, p.OwnerID)
	if err != nil {
		return translate(err)
	}
	name := map[string]string{githost.Gitea: "Gitea", githost.GitHub: "GitHub"}[r.Provider]
	return s.tx(ctx, &Actor{User: &owner, Source: domain.SourceSystem, Client: name}, func(tx *Tx) error {
		n, err := tx.AddDelivery(ctx, id, e.Delivery)
		if err != nil || n == 0 {
			return err
		}
		if err := tx.NoteEvent(ctx, id, e.Kind); err != nil {
			return err
		}
		if r.RemoteID == 0 || e.Private != r.Private {
			if _, err := tx.Exec(ctx, `update repositories set remote_id = $2, private = $3 where id = $1`, id, e.Remote, e.Private); err != nil {
				return err
			}
			r.Private = e.Private
		}
		if p.ArchivedAt != nil {
			return nil
		}
		switch {
		case e.Pull != nil:
			err = tx.gitPull(ctx, p, r, e)
		case e.Checks != nil:
			err = tx.gitChecks(ctx, r, e)
		case e.Release != nil:
			err = tx.AddGitEvent(ctx, db.AddGitEventParams{RepositoryID: r.ID, ProjectID: p.ID, Kind: "release", Title: domain.Shorten(e.Release.Name, 200), Url: e.Release.URL, Actor: e.Actor})
		case e.Kind == "push":
			err = tx.gitPush(ctx, p, r, e)
		}
		if err != nil {
			return err
		}
		return tx.projectEvent(ctx, "project", p)
	})
}

func (tx *Tx) mentioned(ctx context.Context, p db.Project, refs []domain.Ref) ([]db.Issue, error) {
	var out []db.Issue
	seen := map[int32]bool{}
	for _, ref := range refs {
		if ref.Project != p.Key || seen[ref.Number] {
			continue
		}
		seen[ref.Number] = true
		i, err := tx.IssueByNumber(ctx, p.ID, ref.Number)
		if missing(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, nil
}

func (tx *Tx) gitPush(ctx context.Context, p db.Project, r db.Repository, e githost.Event) error {
	if e.Partial {
		if err := tx.SetHistoryGap(ctx, r.ID, true); err != nil {
			return err
		}
		if err := tx.enqueue(ctx, JobRepository, r.ID.String(), map[string]any{"repository": r.ID, "branch": e.Branch}, 5); err != nil {
			return err
		}
	}
	return tx.gitCommits(ctx, p, r, e.Actor, e.Commits)
}

func (tx *Tx) gitCommits(ctx context.Context, p db.Project, r db.Repository, actor string, commits []githost.Commit) error {
	for _, c := range commits {
		if len(c.SHA) != 40 && len(c.SHA) != 64 {
			continue
		}
		issues, err := tx.mentioned(ctx, p, domain.CommitRefs(c.Message))
		if err != nil {
			return err
		}
		title := domain.Shorten(strings.SplitN(c.Message, "\n", 2)[0], 200)
		for _, i := range issues {
			n, err := tx.AddCommit(ctx, db.AddCommitParams{RepositoryID: r.ID, Sha: c.SHA, IssueID: i.ID, Title: title, Author: domain.Shorten(c.Author, 100), CommittedAt: c.Time})
			if err != nil {
				return err
			}
			shown, err := tx.CommitShown(ctx, i.ID, c.SHA, r.ID, r.Private)
			if err != nil {
				return err
			}
			if n == 0 || shown {
				continue
			}
			link := tx.s.repoURL(r.Provider, r.Owner, r.Name) + "/commit/" + c.SHA
			if err := tx.AddGitEvent(ctx, db.AddGitEventParams{RepositoryID: r.ID, ProjectID: p.ID, Kind: "commit", Title: title, Url: link, Actor: domain.Shorten(c.Author, 100), IssueID: &i.ID}); err != nil {
				return err
			}
			if err := tx.signal(ctx, i, "commit"); err != nil {
				return err
			}
		}
	}
	return nil
}

// BackfillCommits adds history that a shortened webhook left out.
func (s *Service) BackfillCommits(ctx context.Context, id uuid.UUID, commits []githost.Commit) error {
	return s.tx(ctx, &Actor{Source: domain.SourceSystem}, func(tx *Tx) error {
		r, err := tx.GetRepository(ctx, id)
		if err != nil {
			return err
		}
		p, err := tx.GetProject(ctx, r.ProjectID)
		if err != nil {
			return err
		}
		if err := tx.gitCommits(ctx, p, r, "", commits); err != nil {
			return err
		}
		return tx.SetHistoryGap(ctx, id, false)
	})
}

func (tx *Tx) gitPull(ctx context.Context, p db.Project, r db.Repository, e githost.Event) error {
	issues, err := tx.mentioned(ctx, p, append(domain.CommitRefs(e.Pull.Title+"\n"+e.Pull.Body), domain.BranchRefs(e.Pull.Branch)...))
	if err != nil {
		return err
	}
	var was string
	_ = tx.QueryRow(ctx, `select state from pulls where repository_id = $1 and number = $2`, r.ID, e.Pull.Number).Scan(&was)
	pull, err := tx.SavePull(ctx, db.SavePullParams{RepositoryID: r.ID, Number: e.Pull.Number, Title: domain.Shorten(e.Pull.Title, 200), Url: e.Pull.URL, State: e.Pull.State, Author: e.Pull.Author, Branch: e.Pull.Branch})
	if err != nil {
		return err
	}
	for _, i := range issues {
		if _, err := tx.LinkPull(ctx, r.ID, pull.Number, i.ID); err != nil {
			return err
		}
	}
	linked, err := tx.PullIssues(ctx, r.ID, pull.Number)
	if err != nil || was == pull.State {
		return err
	}
	for _, id := range linked {
		i, err := tx.GetIssue(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.AddGitEvent(ctx, db.AddGitEventParams{RepositoryID: r.ID, ProjectID: p.ID, Kind: "pull_" + pull.State, Title: pull.Title, Url: pull.Url, Actor: pull.Author, IssueID: &i.ID}); err != nil {
			return err
		}
		if err := tx.signal(ctx, i, "pull"); err != nil {
			return err
		}
		if err := tx.pullRule(ctx, p, i, pull.State); err != nil {
			return err
		}
	}
	return nil
}

// pullRule moves an issue only when the owner turned the rule on.
func (tx *Tx) pullRule(ctx context.Context, p db.Project, i db.Issue, state string) error {
	to := map[string]*uuid.UUID{"open": p.PullOpenedStatus, "merged": p.PullMergedStatus}[state]
	if to == nil || i.Intake != domain.IntakeAccepted || i.ClosedAt != nil || same(i.StatusID, to) {
		return nil
	}
	from, err := tx.GetStatus(ctx, *i.StatusID)
	if err != nil {
		return err
	}
	target, err := tx.GetStatus(ctx, *to)
	if err != nil {
		return err
	}
	if slices.Index(domain.Groups, target.Grp) <= slices.Index(domain.Groups, from.Grp) {
		return nil
	}
	err = tx.savepoint(ctx, func() error {
		_, err := tx.move(ctx, i.ID.String(), Move{Version: i.Version, StatusID: to, Confirm: true, Verification: "merged pull request"})
		return err
	})
	if e := domain.AsError(err); err != nil && e.Status < 500 {
		return tx.record(ctx, i, "rule_failed", map[string]any{"error": e.Error(), "to": target.Name})
	}
	return err
}

// savepoint undoes a failed step and keeps the rest of the transaction.
func (tx *Tx) savepoint(ctx context.Context, fn func() error) error {
	if _, err := tx.Exec(ctx, "savepoint step"); err != nil {
		return err
	}
	if err := fn(); err != nil {
		if _, rerr := tx.Exec(ctx, "rollback to savepoint step"); rerr != nil {
			return rerr
		}
		return err
	}
	_, err := tx.Exec(ctx, "release savepoint step")
	return err
}

func (tx *Tx) gitChecks(ctx context.Context, r db.Repository, e githost.Event) error {
	pulls, err := tx.SetPullChecks(ctx, r.ID, e.Checks.Branch, e.Checks.State)
	if err != nil {
		return err
	}
	for _, p := range pulls {
		linked, err := tx.PullIssues(ctx, r.ID, p.Number)
		if err != nil {
			return err
		}
		for _, id := range linked {
			i, err := tx.GetIssue(ctx, id)
			if err != nil {
				return err
			}
			if err := tx.signal(ctx, i, "pull"); err != nil {
				return err
			}
		}
	}
	return nil
}

type GitEventView struct {
	Provider string `json:"provider"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Actor    string `json:"actor"`
	Issue    string `json:"issue,omitempty"`
	At       string `json:"created_at"`
}

func (s *Service) GitFeed(ctx context.Context, a *Actor, key string) ([]GitEventView, error) {
	x, err := s.Allowed(ctx, a, key, ReadProject)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.GitEvents(ctx, x.Project.ID)
	out := []GitEventView{}
	for _, e := range rows {
		if !codeReader(a, x, e.Private, e.Audience) {
			continue
		}
		v := GitEventView{Provider: e.Provider, Kind: e.Kind, Title: e.Title, URL: e.Url, Actor: e.Actor, At: e.CreatedAt.UTC().Format("2006-01-02T15:04:05Z")}
		if e.Number > 0 {
			v.Issue = refOf(x.Project.Key, e.Number)
		}
		out = append(out, v)
	}
	return out, translate(err)
}
