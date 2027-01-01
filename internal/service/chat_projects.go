package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/githost"
)

type ChatRepository struct {
	ID          int64    `json:"-"`
	URL         string   `json:"url"`
	Branch      string   `json:"default_branch"`
	Private     bool     `json:"private"`
	Description string   `json:"description,omitempty"`
	Branches    []string `json:"branches,omitempty"`
	Readme      string   `json:"readme,omitempty"`
	Project     string   `json:"existing_project,omitempty"`
}

func (s *Service) catalogRepo(raw string) (githost.Repo, error) {
	p, o, n, err := s.parseRepository(raw)
	return githost.Repo{Provider: p, Owner: o, Name: n}, err
}

// FindRepositories restricts the server catalog to interactive administrator sessions.
func (s *Service) FindRepositories(ctx context.Context, a *Actor, provider, query string) ([]ChatRepository, error) {
	if s.opt.Catalog == nil || s.mayChat(a) != nil || !a.User.IsAdmin || domain.HasSecret(query) || len(query) > 180 {
		return nil, domain.ErrForbidden
	}
	provider = strings.ToLower(provider)
	query = strings.TrimSpace(query)
	if strings.HasPrefix(query, "github.com/") {
		query = "https://" + query
	}
	if strings.Contains(query, "://") {
		r, err := s.catalogRepo(query)
		if err != nil {
			return nil, err
		}
		provider, query = r.Provider, r.Owner+"/"+r.Name
	}
	if query == "" || !domain.In([]string{githost.GitHub, githost.Gitea}, provider) {
		return nil, domain.ErrInvalid
	}
	exact := strings.Contains(query, "/")
	var entries []githost.Entry
	if exact {
		r, err := s.catalogRepo(s.repoURL(provider, strings.SplitN(query, "/", 2)[0], strings.SplitN(query, "/", 2)[1]))
		if err != nil {
			return nil, err
		}
		entry, err := s.opt.Catalog.Lookup(ctx, r)
		if err != nil {
			return nil, err
		}
		entries = []githost.Entry{entry}
	} else {
		var err error
		entries, err = s.opt.Catalog.Search(ctx, provider, query)
		if err != nil {
			return nil, err
		}
	}
	var out []ChatRepository
	for _, e := range entries {
		owner, name, ok := strings.Cut(e.FullName, "/")
		if !ok || e.ID <= 0 || domain.HasSecret(e.FullName) {
			continue
		}
		addr := s.repoURL(provider, owner, name)
		r, err := s.catalogRepo(addr)
		if err != nil {
			continue
		}
		v := ChatRepository{ID: e.ID, URL: addr, Private: e.Private}
		err = s.pool.QueryRow(ctx, `select p.key from projects p join repositories r on p.id=r.project_id where p.owner_id=$1 and r.provider=$2 and lower(r.owner)=lower($3) and lower(r.name)=lower($4) order by p.created_at limit 1`, a.User.ID, provider, owner, name).Scan(&v.Project)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if !e.Private {
			if !domain.HasSecret(e.Description) {
				v.Description = domain.Shorten(e.Description, 400)
			}
			if !domain.HasSecret(e.Branch) {
				v.Branch = e.Branch
			}
			if exact {
				branches, readme := s.opt.Catalog.Preview(ctx, r)
				for _, b := range branches {
					if !domain.HasSecret(b) {
						v.Branches = append(v.Branches, b)
					}
				}
				if !domain.HasSecret(readme) {
					v.Readme = domain.Shorten(readme, 2800)
				}
			}
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) confirmChatProject(ctx context.Context, a *Actor, act *ChatAction) error {
	if a.interactive(false) != nil || !a.User.IsAdmin || s.opt.Catalog == nil || act.RemoteID == 0 {
		return domain.ErrForbidden
	}
	repo, err := s.catalogRepo(act.Repository)
	if err != nil {
		return err
	}
	remote, err := s.opt.Catalog.Lookup(ctx, repo)
	if err != nil || remote.ID != act.RemoteID || (remote.Private && act.Visibility != "private") {
		return domain.ErrForbidden.WithMessage("Could not verify repository access or visibility")
	}
	var r db.Repository
	var key string
	err = s.tx(ctx, a, func(tx *Tx) error {
		// Different threads may confirm the same remote with different suggested keys.
		if _, err := tx.Exec(ctx, "select pg_advisory_xact_lock(hashtext($1))", strings.ToLower(act.Repository)); err != nil {
			return err
		}
		var id uuid.UUID
		err := tx.QueryRow(ctx, `select p.key,r.id from projects p join repositories r on p.id=r.project_id where p.owner_id=$1 and r.provider=$2 and lower(r.owner)=lower($3) and lower(r.name)=lower($4) order by p.created_at limit 1`, a.User.ID, repo.Provider, repo.Owner, repo.Name).Scan(&key, &id)
		if errors.Is(err, pgx.ErrNoRows) {
			if act.Result != "" {
				return domain.ErrNotFound
			}
			p, err := tx.createProject(ctx, CreateProject{Key: act.Project, Name: act.Title, Description: act.Body, Visibility: act.Visibility, Repository: act.Repository})
			if err != nil {
				return err
			}
			key = p.Key
			r, err = tx.MainRepository(ctx, p.ID)
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			if key != act.Project {
				return domain.Invalid("key", "This key is already taken")
			}
			var x Access
			r, x, err = tx.ownRepository(ctx, id)
			if err != nil {
				return err
			}
			if x.Project.Visibility != act.Visibility || r.RemoteID != 0 && r.RemoteID != remote.ID {
				return domain.ErrForbidden
			}
		}
		if len(r.HookSecret) == 0 {
			_, r.HookSecret = Secret("")
			if err := tx.SetHookSecret(ctx, r.ID, r.HookSecret); err != nil {
				return err
			}
			if err := tx.audit(ctx, "repository.webhook", repo.Owner+"/"+repo.Name, &r.ProjectID, nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	act.Result = key
	if r.LastEventAt != nil {
		act.HookStatus = "Delivery confirmed"
		return nil
	}
	failed := domain.ErrForbidden.WithMessage("The project exists. Allow webhook management and retry setup.")
	if s.opt.HookSetup == nil {
		return failed
	}
	dest := s.repositoryView(ctx, r, true).HookURL
	if err = s.opt.HookSetup.EnsurePushHook(ctx, repo, dest, string(s.hookSecret(r))); err != nil {
		return failed
	}
	act.HookStatus = "Test sent, waiting for delivery"
	for range 6 {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
		if current, e := s.q.GetRepository(ctx, r.ID); e == nil && current.LastEventAt != nil {
			act.HookStatus = "Delivery confirmed"
			break
		}
	}
	return nil
}
