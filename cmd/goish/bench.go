package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type shot struct {
	class  string
	took   time.Duration
	failed bool
}

type load struct {
	base, token string
	http        *http.Client
	mu          sync.Mutex
	shots       []shot
}

// limits are the server-side targets of the specification for p95.
var limits = map[string]time.Duration{"card": 30 * time.Millisecond, "list": 30 * time.Millisecond, "board": 80 * time.Millisecond, "my board": 80 * time.Millisecond, "create": 60 * time.Millisecond, "move": 60 * time.Millisecond, "comment": 60 * time.Millisecond, "edit": 60 * time.Millisecond, "search": 150 * time.Millisecond}

// bench sends a mixed load to a seeded tracker: BENCH_RPS requests per second for BENCH_SECONDS.
func bench(ctx context.Context, args []string) error {
	l := &load{base: env("GOISH_URL", "http://127.0.0.1:8080"), token: os.Getenv("GOISH_TOKEN"), http: &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 200}}}
	if len(args) > 0 {
		l.base = strings.TrimRight(args[0], "/")
	}
	if l.token == "" {
		return errors.New("GOISH_TOKEN is empty, take it from the seed command")
	}
	rps, _ := strconv.Atoi(env("BENCH_RPS", "50"))
	seconds, _ := strconv.Atoi(env("BENCH_SECONDS", "60"))
	if rps < 1 || seconds < 1 {
		return errors.New("BENCH_RPS and BENCH_SECONDS must be positive")
	}
	tick := time.NewTicker(time.Second / time.Duration(rps))
	defer tick.Stop()
	stop := time.After(time.Duration(seconds) * time.Second)
	var wg sync.WaitGroup
	for n := 0; ; n++ {
		select {
		case <-tick.C:
			wg.Go(func() { l.one(ctx, n) })
			continue
		case <-ctx.Done():
		case <-stop:
		}
		break
	}
	wg.Wait()
	return l.report()
}

func (l *load) one(ctx context.Context, n int) {
	r := rand.New(rand.NewPCG(uint64(n), 7))
	ref := fmt.Sprintf("LOAD1-%d", 1+r.IntN(20000))
	switch k := r.IntN(100); {
	case k < 30:
		l.call(ctx, "card", "GET", "/issues/"+ref, nil)
	case k < 50:
		l.call(ctx, "list", "GET", fmt.Sprintf("/issues?project=LOAD%d&sort=priority", 1+r.IntN(40)), nil)
	case k < 62:
		l.call(ctx, "board", "GET", "/projects/LOAD1/board", nil)
	case k < 72:
		l.call(ctx, "my board", "GET", "/me/board", nil)
	case k < 80:
		l.call(ctx, "search", "GET", "/search?q="+[]string{"timeline", "экспорт", "camera", "память", "LOAD1-77"}[r.IntN(5)], nil)
	case k < 85:
		l.call(ctx, "create", "POST", "/projects/LOAD2/issues", map[string]any{"title": fmt.Sprint("Bench ", n)})
	case k < 91:
		l.call(ctx, "comment", "POST", "/issues/"+ref+"/comments", map[string]any{"body": fmt.Sprint("Bench ", n)})
	default:
		var card struct {
			Version int64 `json:"version"`
		}
		if json.Unmarshal(l.call(ctx, "card", "GET", "/issues/"+ref, nil), &card) != nil {
			return
		}
		if k < 96 {
			l.call(ctx, "move", "POST", "/issues/"+ref+"/move", map[string]any{"version": card.Version, "group": []string{"todo", "in_progress", "review"}[r.IntN(3)], "confirm": true})
		} else {
			l.call(ctx, "edit", "PATCH", "/issues/"+ref, map[string]any{"version": card.Version, "title": fmt.Sprint("Load bench ", n)})
		}
	}
}

func (l *load) call(ctx context.Context, class, method, path string, in any) []byte {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, l.base+"/api/v1"+path, body)
	if err != nil {
		return nil
	}
	r.Header.Set("Authorization", "Bearer "+l.token)
	r.Header.Set("Content-Type", "application/json")
	began := time.Now()
	res, err := l.http.Do(r)
	s := shot{class: class, failed: err != nil}
	var out []byte
	if err == nil {
		out, _ = io.ReadAll(res.Body)
		_ = res.Body.Close()
		s.failed = res.StatusCode >= 400 && res.StatusCode != http.StatusConflict && res.StatusCode != http.StatusPreconditionFailed
	}
	s.took = time.Since(began)
	l.mu.Lock()
	l.shots = append(l.shots, s)
	l.mu.Unlock()
	return out
}

func (l *load) report() error {
	by := map[string][]time.Duration{}
	failed := 0
	for _, s := range l.shots {
		by[s.class] = append(by[s.class], s.took)
		if s.failed {
			failed++
		}
	}
	names := make([]string, 0, len(by))
	for n := range by {
		names = append(names, n)
	}
	slices.Sort(names)
	fmt.Printf("%-10s %8s %9s %9s %9s %9s\n", "class", "requests", "p50", "p95", "p99", "target")
	slow := []string{}
	for _, n := range names {
		d := by[n]
		slices.Sort(d)
		at := func(p float64) time.Duration {
			return d[min(int(float64(len(d))*p), len(d)-1)].Round(100 * time.Microsecond)
		}
		fmt.Printf("%-10s %8d %9s %9s %9s %9s\n", n, len(d), at(.5), at(.95), at(.99), limits[n])
		if at(.95) > limits[n] {
			slow = append(slow, n)
		}
	}
	fmt.Printf("total %d, failed %d\n", len(l.shots), failed)
	if len(slow) > 0 || failed*1000 > len(l.shots) {
		return fmt.Errorf("targets are not met: %s, failed %d", strings.Join(slow, ", "), failed)
	}
	return nil
}
