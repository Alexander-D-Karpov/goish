package service

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"go.akarpov.ru/goish/internal/domain"
)

type SetActual struct {
	Version int64  `json:"version"`
	Minutes *int32 `json:"minutes"`
	Clear   bool   `json:"clear,omitempty"`
}

func (s *Service) SetActual(ctx context.Context, a *Actor, ref string, in SetActual) (IssueRef, error) {
	return run(ctx, s, a, "set_actual", in, func(tx *Tx) (IssueRef, error) {
		i, x, err := tx.lock(ctx, ref, EditIssue, in.Version)
		if err != nil {
			return IssueRef{}, err
		}
		if in.Clear {
			_, err = tx.Exec(ctx, "delete from issue_actuals where issue_id=$1", i.ID)
		} else {
			if in.Minutes == nil || *in.Minutes < 0 || *in.Minutes > 525600 {
				return IssueRef{}, domain.Invalid("minutes", "Enter 0 to 525600 minutes")
			}
			_, err = tx.Exec(ctx, `insert into issue_actuals(issue_id,minutes,scope,low,likely,high) values($1,$2,$3,$4,$5,$6)
     on conflict(issue_id) do update set minutes=excluded.minutes, recorded_at=now()`, i.ID, in.Minutes, i.EstScope, i.EstMin, i.EstLikely, i.EstMax)
		}
		if err != nil {
			return IssueRef{}, err
		}
		if i, err = tx.save(ctx, i); err != nil {
			return IssueRef{}, err
		}
		return s.issueRef(x.Project, i), tx.record(ctx, i, "actual", nil)
	})
}

type Comparison struct {
	Scope  string `json:"scope"`
	Low    int32  `json:"min_minutes"`
	Likely int32  `json:"likely_minutes"`
	High   int32  `json:"max_minutes"`
	Delta  int32  `json:"difference_minutes"`
	Range  string `json:"range"`
}

func (s *Service) loadActual(ctx context.Context, d *Detail) error {
	if !d.Access.Member {
		return nil
	}
	var e Comparison
	err := s.pool.QueryRow(ctx, `select minutes,coalesce(scope,''),coalesce(low,0),coalesce(likely,0),coalesce(high,0) from issue_actuals where issue_id=$1`, d.ID).Scan(&d.ActualMinutes, &e.Scope, &e.Low, &e.Likely, &e.High)
	if missing(err) {
		return nil
	}
	if err != nil {
		return translate(err)
	}
	if e.Likely > 0 {
		e.Delta = *d.ActualMinutes - e.Likely
		e.Range = "within"
		if *d.ActualMinutes < e.Low {
			e.Range = "below"
		} else if *d.ActualMinutes > e.High {
			e.Range = "above"
		}
		d.Comparison = &e
	}
	return nil
}

type Calibration struct {
	Type    string `json:"type"`
	Scope   string `json:"scope"`
	Samples int64  `json:"samples"`
	Percent int32  `json:"median_actual_percent_of_likely"`
}

func (s *Service) EstimateHistory(ctx context.Context, a *Actor, key string) ([]Calibration, error) {
	x, err := s.Allowed(ctx, a, key, ReadIssues)
	if err != nil {
		return nil, err
	}
	if !x.Member {
		return nil, domain.ErrForbidden
	}
	return s.calibration(ctx, x.Project.ID)
}

func (s *Service) calibration(ctx context.Context, id uuid.UUID) ([]Calibration, error) {
	return many[Calibration](ctx, s.pool, `select type,scope,count(*) as samples,
   round((percentile_cont(0.5) within group(order by ratio))::numeric)::int as percent
   from (select i.type,a.scope,100.0*a.minutes/a.likely as ratio from issue_actuals a join issues i on i.id=a.issue_id
    where i.project_id=$1 and i.hidden_at is null and i.intake='accepted' and a.minutes>0 and a.likely>0
    order by a.recorded_at desc limit 200) sample group by type,scope order by type,scope`, id)
}

func (s *Service) effortBrief(ctx context.Context, d Detail) ([]string, error) {
	if !d.Access.Member {
		return nil, nil
	}
	lines := []string{"Track active work only. Move to in_progress before work, then review as soon as the code is ready. Verify your own work, deploy when authorized and check the live result. Record cumulative minutes with set_issue_actual and expected_version. Move immediately to testing for the user. Only mark done on explicit instruction."}
	if d.Estimate != nil {
		e := d.Estimate
		lines = append(lines, fmt.Sprintf("Estimate (%s), min/likely/max in minutes %d/%d/%d", e.Scope, e.Min, e.Likely, e.Max))
	}
	if d.ActualMinutes != nil {
		lines = append(lines, fmt.Sprintf("Already logged %d min", *d.ActualMinutes))
	}
	if e := d.Comparison; e != nil {
		lines = append(lines, fmt.Sprintf("Original likely %d min, deviation %+d min (%s range)", e.Likely, e.Delta, e.Range))
	}
	h, err := s.calibration(ctx, d.Access.Project.ID)
	for _, v := range h {
		if v.Type == d.Type {
			lines = append(lines, fmt.Sprintf("Project %s %s, median actual %d%% of likely across %d estimates", v.Type, v.Scope, v.Percent, v.Samples))
		}
	}
	return lines, err
}
