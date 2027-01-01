package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type Policy struct {
	Version      int64    `json:"version"`
	Mode         string   `json:"mode" jsonschema:"off, suggest or auto"`
	ReadCode     bool     `json:"read_code"`
	ReadProjects bool     `json:"read_projects"`
	AskAuthor    bool     `json:"ask_author"`
	Branch       string   `json:"branch"`
	Directories  []string `json:"directories"`
	DailyRuns    int32    `json:"daily_runs"`
	DailyTokens  int32    `json:"daily_tokens"`
	Memory       string   `json:"memory,omitempty" jsonschema:"off, suggest or auto: how Codex keeps decisions of the project"`
	Rules        string   `json:"rules,omitempty" jsonschema:"instructions of the owner for the agent"`
}

type PolicyView struct {
	Policy
	RunsToday   int64 `json:"runs_today"`
	TokensToday int64 `json:"tokens_today"`
}

func policyView(p db.AnalysisPolicy) Policy {
	return Policy{p.Version, p.Mode, p.ReadCode, p.ReadProjects, p.AskAuthor, p.Branch, p.Directories, p.DailyRuns, p.DailyTokens, p.Memory, p.Rules}
}

func (s *Service) SetPolicy(ctx context.Context, a *Actor, key string, in Policy) (Policy, error) {
	return run(ctx, s, a, "set_policy", in, func(tx *Tx) (Policy, error) {
		x, err := s.lockedProject(ctx, tx, key, Administer, -1)
		if err != nil {
			return in, err
		}
		if !domain.In([]string{"off", "suggest", "auto"}, in.Mode) {
			return in, domain.Invalid("mode", "Choose a mode from the list")
		}
		if in.DailyRuns < 1 || in.DailyRuns > 10000 || in.DailyTokens < 1000 || in.DailyTokens > 100_000_000 {
			return in, domain.Invalid("daily_runs", "Set a positive daily limit")
		}
		old, err := tx.GetPolicy(ctx, x.Project.ID)
		if err != nil {
			return in, err
		}
		if in.Version != old.Version {
			return in, stale(in.Version, old.Version)
		}
		if in.Memory == "" {
			in.Memory = old.Memory
		}
		if !domain.In([]string{"off", "suggest", "auto"}, in.Memory) {
			return in, domain.Invalid("memory", "Choose a mode from the list")
		}
		if in.Rules, err = domain.Text("rules", strings.TrimSpace(in.Rules), 8000); err != nil {
			return in, err
		}
		p, err := tx.SavePolicy(ctx, db.SavePolicyParams{ProjectID: x.Project.ID, Mode: in.Mode, ReadCode: in.ReadCode, ReadProjects: in.ReadProjects, AskAuthor: in.AskAuthor, Branch: strings.TrimSpace(in.Branch),
			Directories: cleanList(in.Directories, 20, 200), DailyRuns: in.DailyRuns, DailyTokens: in.DailyTokens, Memory: in.Memory, Rules: in.Rules})
		if err != nil {
			return in, err
		}
		return policyView(p), tx.audit(ctx, "codex.policy", key, &x.Project.ID, map[string]any{"mode": in.Mode, "code": in.ReadCode, "projects": in.ReadProjects, "memory": in.Memory})
	})
}

// untilLimit tells how long to wait when the project or the whole server has spent its day.
func (s *Service) untilLimit(ctx context.Context, p db.AnalysisPolicy, c CodexSettings, requester *uuid.UUID) (time.Duration, error) {
	day, err := s.q.SpentToday(ctx, &p.ProjectID)
	if err != nil {
		return 0, translate(err)
	}
	all, err := s.q.SpentToday(ctx, nil)
	if err != nil {
		return 0, translate(err)
	}
	runsExceeded := day.Runs >= int64(p.DailyRuns) || all.Runs >= c.DailyRuns
	if runsExceeded && requester != nil {
		user, err := s.q.GetUser(ctx, *requester)
		if err != nil {
			return 0, translate(err)
		}
		runsExceeded = !user.IsAdmin
	}
	if runsExceeded || day.Tokens >= int64(p.DailyTokens) || all.Tokens >= c.DailyTokens {
		return time.Until(s.now().UTC().Truncate(24 * time.Hour).Add(24*time.Hour + time.Minute)), nil
	}
	return 0, nil
}

// CodexSettings live in the database; account secrets stay inside the Codex container.
type CodexSettings struct {
	Paused      bool       `json:"paused"`
	Connected   bool       `json:"connected"`
	Generation  int64      `json:"generation"`
	Model       string     `json:"model"`
	Effort      string     `json:"effort"`
	DailyRuns   int64      `json:"daily_runs"`
	DailyTokens int64      `json:"daily_tokens"`
	ChatDirect  bool       `json:"chat_creates_at_once"`
	CheckedAt   *time.Time `json:"checked_at"`
	LastError   string     `json:"last_error"`
}

func (s *Service) codexSettings(ctx context.Context, q *db.Queries) (CodexSettings, error) {
	c := CodexSettings{Model: DefaultModel, Effort: DefaultEffort, DailyRuns: 200, DailyTokens: 6_000_000, ChatDirect: true}
	v, err := q.GetSetting(ctx, "codex")
	if missing(err) {
		return c, nil
	}
	if err != nil {
		return c, translate(err)
	}
	return c, json.Unmarshal(v, &c)
}

// ChangeCodex edits settings under a lock; a new generation retires results of the old account.
func (s *Service) ChangeCodex(ctx context.Context, a *Actor, action string, change func(*CodexSettings)) (CodexSettings, error) {
	var c CodexSettings
	err := s.tx(ctx, a, func(tx *Tx) (err error) {
		if err = tx.serialize(ctx, uuid.Nil, "codex"); err != nil {
			return err
		}
		if c, err = s.codexSettings(ctx, tx.Queries); err != nil {
			return err
		}
		was := c
		change(&c)
		if c.DailyRuns < 1 || c.DailyTokens < 1000 {
			return domain.Invalid("daily_runs", "Set a positive daily limit")
		}
		if was.DailyTokens != c.DailyTokens {
			limits, err := budgets(ctx, tx.Queries, was.DailyTokens)
			if err != nil {
				return err
			}
			limits[s.now().UTC().Format(time.DateOnly)] = c.DailyTokens
			if err = tx.SetSetting(ctx, budgetKey, raw(limits)); err != nil {
				return err
			}
		}
		if err = tx.SetSetting(ctx, "codex", raw(c)); err != nil {
			return err
		}
		if (was.Paused || !was.Connected) && !c.Paused && c.Connected {
			if err = tx.resumeAnalyses(ctx); err != nil {
				return err
			}
		}
		if action == "" {
			return nil
		}
		return tx.audit(ctx, "codex."+action, "", nil, nil)
	})
	return c, err
}

func (tx *Tx) resumeAnalyses(ctx context.Context) error {
	ids, err := tx.PausedIssues(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		i, err := tx.GetIssue(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.reanalyse(ctx, i, true); err != nil {
			return err
		}
	}
	return nil
}

// Admin lets handlers outside this package check the administrator with a recent sign-in.
func (s *Service) Admin(a *Actor, fresh bool) error { return a.admin(fresh) }

func (s *Service) Policy(ctx context.Context, a *Actor, key string) (PolicyView, error) {
	x, err := s.Allowed(ctx, a, key, ReadAnalysis)
	if err != nil {
		return PolicyView{}, err
	}
	if x.Role < domain.RoleMaintainer {
		return PolicyView{}, domain.ErrForbidden
	}
	p, err := s.q.GetPolicy(ctx, x.Project.ID)
	if err != nil {
		return PolicyView{}, translate(err)
	}
	u, err := s.q.SpentToday(ctx, &x.Project.ID)
	return PolicyView{policyView(p), u.Runs, u.Tokens}, translate(err)
}

func (s *Service) CodexSettings(ctx context.Context) (CodexSettings, error) {
	return s.codexSettings(ctx, s.q)
}
