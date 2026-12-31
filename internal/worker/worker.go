// Package worker runs everything that must not delay a request.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/codex"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/githost"
	"go.akarpov.ru/goish/internal/live"
	"go.akarpov.ru/goish/internal/mailer"
	"go.akarpov.ru/goish/internal/metrics"
	"go.akarpov.ru/goish/internal/push"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/triage"
)

type Files interface{ Delete(key string) error }

type Worker struct {
	Service *service.Service
	Triage  *triage.Triager
	Codex   *codex.Admin
	Git     *githost.Client
	Mail    *mailer.Mailer
	Push    *push.Sender
	Files   Files
	Log     *slog.Logger
}

type handler func(ctx context.Context, payload json.RawMessage, last bool) (time.Duration, error)

// Run blocks until ctx ends and lets started jobs finish.
func (w *Worker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	pool := w.Service.Pool()
	wg.Go(func() { live.Relay(ctx, pool, w.Log) })
	wg.Go(func() {
		live.Listen(ctx, pool, w.Log, "goish_outbox", 2*time.Second, func() error {
			for {
				if n, err := w.Service.Deliver(ctx); err != nil || n == 0 {
					return err
				}
			}
		})
	})
	codexJobs := func(kind string) handler {
		return func(ctx context.Context, p json.RawMessage, last bool) (time.Duration, error) {
			return w.Triage.Handle(ctx, kind, p, last)
		}
	}
	wg.Go(func() {
		w.jobs(ctx, 2, map[string]handler{service.JobAnalysis: codexJobs(service.JobAnalysis)})
	})
	wg.Go(func() {
		w.jobs(ctx, 2, map[string]handler{service.JobChat: codexJobs(service.JobChat), service.JobPlan: codexJobs(service.JobPlan)})
	})
	wg.Go(func() {
		w.jobs(ctx, 1, map[string]handler{service.JobMemory: codexJobs(service.JobMemory)})
	})
	quick := map[string]handler{service.JobRepository: w.repository}
	if w.Push != nil {
		quick[service.JobPush] = byID(w.Push.Send)
	}
	if w.Mail != nil {
		quick[service.JobMail], quick[service.JobDigest] = byID(w.Mail.Send), w.digest
		wg.Go(func() { w.Mail.Receive(ctx) })
	}
	wg.Go(func() { w.jobs(ctx, 4, quick) })
	wg.Go(func() { every(ctx, time.Minute, w.minute) })
	wg.Go(func() { every(ctx, time.Hour, w.hour) })
	wg.Wait()
}

func every(ctx context.Context, d time.Duration, work func(context.Context)) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		work(ctx)
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}

func (w *Worker) check(err error, what string) {
	if err != nil && !errors.Is(err, context.Canceled) {
		w.Log.Error("background task failed", "task", what, "error", err)
	}
}

func (w *Worker) minute(ctx context.Context) {
	w.check(w.Service.Remind(ctx), "reminders")
	w.check(w.Service.QueueDigests(ctx), "digests")
	if w.Codex != nil {
		_, err := w.Codex.Sync(ctx)
		w.check(err, "codex state")
	}
}

func (w *Worker) hour(ctx context.Context) {
	keys, err := w.Service.Clean(ctx)
	w.check(err, "cleaning")
	for _, k := range keys {
		w.check(w.Files.Delete(k), "file cleaning")
	}
}

func byID(send func(context.Context, int64) error) handler {
	return func(ctx context.Context, p json.RawMessage, _ bool) (time.Duration, error) {
		var in struct{ Notification int64 }
		if err := json.Unmarshal(p, &in); err != nil {
			return 0, err
		}
		if err := send(ctx, in.Notification); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return 0, err
		}
		return 0, nil
	}
}

func (w *Worker) digest(ctx context.Context, p json.RawMessage, _ bool) (time.Duration, error) {
	var in struct{ User uuid.UUID }
	if err := json.Unmarshal(p, &in); err != nil {
		return 0, err
	}
	return 0, w.Mail.Digest(ctx, in.User)
}

// repository asks the host about a new binding and fills gaps of a shortened push.
func (w *Worker) repository(ctx context.Context, p json.RawMessage, _ bool) (time.Duration, error) {
	var in struct {
		Repository uuid.UUID
		Branch     string
	}
	if err := json.Unmarshal(p, &in); err != nil {
		return 0, err
	}
	r, err := w.Service.Queries().GetRepository(ctx, in.Repository)
	if err != nil {
		return 0, nil
	}
	repo := githost.Repo{Provider: r.Provider, Owner: r.Owner, Name: r.Name}
	if in.Branch != "" {
		list, err := w.Git.Commits(ctx, repo, in.Branch, "", 50)
		if err != nil {
			return 0, err
		}
		return 0, w.Service.BackfillCommits(ctx, r.ID, list)
	}
	info, err := w.Git.Info(ctx, repo)
	if err != nil {
		return 0, err
	}
	return 0, w.Service.RepositoryFacts(ctx, r.ID, info.ID, info.Private, info.Branch)
}

// jobs takes work only while it has free hands, so other replicas can help.
func (w *Worker) jobs(ctx context.Context, hands int, kinds map[string]handler) {
	names := make([]string, 0, len(kinds))
	for k := range kinds {
		names = append(names, k)
	}
	free := make(chan struct{}, hands)
	freed := make(chan struct{}, 1)
	var wg sync.WaitGroup
	defer wg.Wait()
	take := func() error {
		for ctx.Err() == nil && len(free) < hands {
			list, err := w.Service.Queries().TakeJobs(ctx, names, int32(hands-len(free)))
			if err != nil || len(list) == 0 {
				return err
			}
			for _, j := range list {
				free <- struct{}{}
				wg.Go(func() {
					w.job(context.WithoutCancel(ctx), j, kinds[j.Kind])
					<-free
					select {
					case freed <- struct{}{}:
					default:
					}
				})
			}
		}
		return nil
	}
	wg.Go(func() {
		for {
			select {
			case <-freed:
				w.check(take(), "queue")
			case <-ctx.Done():
				return
			}
		}
	})
	live.Listen(ctx, w.Service.Pool(), w.Log, "goish_jobs", 3*time.Second, take)
}

func (w *Worker) job(ctx context.Context, j db.Job, h handler) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	q := w.Service.Queries()
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				w.check(q.ExtendJob(ctx, j.ID), "job lease")
			case <-ctx.Done():
				return
			}
		}
	}()
	last := j.Attempts >= j.MaxAttempts
	wait, err := w.safely(ctx, j, h, last)
	switch {
	case err != nil && last:
		if domain.In([]string{service.JobAnalysis, service.JobChat, service.JobPlan, service.JobMemory}, j.Kind) {
			w.Triage.GiveUp(ctx, j.Kind, j.Payload)
		}
		fallthrough
	case err != nil:
		metrics.Jobs.WithLabelValues(j.Kind, "error").Inc()
		w.Log.Warn("job failed", "kind", j.Kind, "job", j.ID, "attempt", j.Attempts, "error", err)
		delay := time.Duration(1<<min(j.Attempts, 8))*5*time.Second + time.Duration(rand.IntN(3000))*time.Millisecond
		w.check(q.RetryJob(ctx, time.Now().Add(delay), domain.Shorten(err.Error(), 300), j.ID), "job result")
	case wait > 0:
		metrics.Jobs.WithLabelValues(j.Kind, "delayed").Inc()
		w.check(q.DelayJob(ctx, j.ID, time.Now().Add(wait), "waiting"), "job result")
	default:
		metrics.Jobs.WithLabelValues(j.Kind, "done").Inc()
		w.check(q.FinishJob(ctx, j.ID), "job result")
	}
}

func (w *Worker) safely(ctx context.Context, j db.Job, h handler, last bool) (wait time.Duration, err error) {
	defer func() {
		if p := recover(); p != nil {
			w.Log.Error("job panicked", "kind", j.Kind, "panic", p)
			err = errors.New("internal error")
		}
	}()
	return h(ctx, j.Payload, last)
}
