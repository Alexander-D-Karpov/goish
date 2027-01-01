package service

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"time"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

// Usage counts Goish requests, not activity in other clients sharing the account.
type Usage struct {
	Period, From, To, Today                                    string
	Runs, Done, Failed, Running, Input, Output, Tokens, Budget int64
	Days                                                       int
	Kinds, ByDay                                               []UsageRow
	PeakRuns, PeakTokens                                       int64
}

type UsageRow struct {
	Kind, Day                         string
	Runs, Done, Failed, Input, Output int64
}

func (k UsageRow) Tokens() int64 { return k.Input + k.Output }

// The database enforces daily limits at midnight UTC. Both date inputs are inclusive.
func usageDates(now time.Time, period, from, to string) (Usage, time.Time, time.Time, error) {
	today := now.UTC().Truncate(24 * time.Hour)
	start, end := today, today
	switch period {
	case "", "today":
		period = "today"
	case "yesterday":
		start = today.AddDate(0, 0, -1)
		end = start
	case "7d":
		start = today.AddDate(0, 0, -6)
	case "30d":
		start = today.AddDate(0, 0, -29)
	case "custom":
		a, errA := time.Parse(time.DateOnly, from)
		b, errB := time.Parse(time.DateOnly, to)
		if errA != nil || errB != nil || b.Before(a) || b.After(today) || a.Year() < 1 {
			return Usage{}, start, end, domain.Invalid("from", "Choose a valid date range ending no later than today")
		}
		start, end = a, b
	default:
		return Usage{}, start, end, domain.Invalid("period", "Unknown period")
	}
	u := Usage{Period: period, From: start.Format(time.DateOnly), To: end.Format(time.DateOnly), Today: today.Format(time.DateOnly), Days: int((end.Unix()-start.Unix())/86400) + 1}
	return u, start, end.AddDate(0, 0, 1), nil
}

const budgetKey = "codex.daily_token_history"

// The empty key is the limit before the first recorded change. The last
// setting of each UTC day governs that day, including the current one.
func budgets(ctx context.Context, q *db.Queries, initial int64) (map[string]int64, error) {
	v, err := q.GetSetting(ctx, budgetKey)
	limits := map[string]int64{"": initial}
	if missing(err) {
		return limits, nil
	}
	if err != nil {
		return nil, translate(err)
	}
	if err = json.Unmarshal(v, &limits); err != nil {
		return nil, err
	}
	return limits, nil
}

func periodBudget(limits map[string]int64, start, until time.Time) (int64, error) {
	var dates []string
	for date := range limits {
		if date != "" {
			dates = append(dates, date)
		}
	}
	slices.Sort(dates)
	rate := limits[""]
	var total int64
	add := func(end time.Time) error {
		days := (end.Unix() - start.Unix()) / 86400
		if days > 0 && rate > (math.MaxInt64-total)/days {
			return domain.Invalid("daily_tokens", "Token limit is too large")
		}
		total += days * rate
		start = end
		return nil
	}
	for _, date := range dates {
		at, err := time.Parse(time.DateOnly, date)
		if err != nil {
			return 0, err
		}
		if !at.Before(until) {
			break
		}
		if at.After(start) {
			if err = add(at); err != nil {
				return 0, err
			}
		}
		rate = limits[date]
	}
	if err := add(until); err != nil {
		return 0, err
	}
	return total, nil
}

func (s *Service) CodexUsage(ctx context.Context, a *Actor, period, from, to string) (Usage, error) {
	if err := s.Admin(a, false); err != nil {
		return Usage{}, err
	}
	u, start, until, err := usageDates(s.now(), period, from, to)
	if err != nil {
		return Usage{}, err
	}
	settings, err := s.CodexSettings(ctx)
	if err != nil {
		return Usage{}, err
	}
	limits, err := budgets(ctx, s.q, settings.DailyTokens)
	if err != nil {
		return Usage{}, err
	}
	if u.Budget, err = periodBudget(limits, start, until); err != nil {
		return Usage{}, err
	}
	// Compute the two breakdowns from one snapshot, even while a run is finishing.
	rows, err := many[UsageRow](ctx, s.pool, `select coalesce(kind, '') as kind, coalesce(day, '') as day,
 count(*) as runs, count(*) filter(where state='done') as done, count(*) filter(where state='failed') as failed,
 sum(tokens_in) as input, sum(tokens_out) as output
 from (select kind, state, tokens_in, tokens_out, to_char(started_at at time zone 'UTC', 'YYYY-MM-DD') as day
       from agent_runs where started_at >= $1 and started_at < $2) r
 group by grouping sets ((kind), (day))
 order by day, sum(tokens_in) + sum(tokens_out) desc, kind`, start, until)
	if err != nil {
		return Usage{}, err
	}
	for _, k := range rows {
		if k.Day != "" {
			u.ByDay = append(u.ByDay, k)
			u.PeakRuns = max(u.PeakRuns, k.Runs)
			u.PeakTokens = max(u.PeakTokens, k.Tokens())
			continue
		}
		u.Kinds = append(u.Kinds, k)
		u.Runs += k.Runs
		u.Done += k.Done
		u.Failed += k.Failed
		u.Input += k.Input
		u.Output += k.Output
	}
	u.Running = u.Runs - u.Done - u.Failed
	u.Tokens = u.Input + u.Output
	return u, nil
}
