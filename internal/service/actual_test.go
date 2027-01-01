package service_test

import (
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
	"go.akarpov.ru/goish/internal/testkit"
	"strings"
	"testing"
)

func TestActual(t *testing.T) {
	s := testkit.Service(t)
	ctx := t.Context()
	a, b := testkit.User(t, s, "owner"), testkit.User(t, s, "visitor")
	testkit.Project(t, s, a, "APP", true)
	testkit.Project(t, s, a, "OTHER", false)
	e := domain.Estimate{Scope: "delivery", Min: 20, Likely: 30, Max: 40, Confidence: "medium"}
	i := testkit.Issue(t, s, a, "APP", service.CreateIssue{Estimate: &e})
	in := service.SetActual{Version: i.Version, Minutes: ptr(int32(45))}
	if _, err := s.SetActual(ctx, b, i.Key, in); err == nil {
		t.Fatal("guest write")
	}
	r := must(s.SetActual(ctx, a, i.Key, in))(t)
	_, err := s.SetActual(ctx, a, i.Key, in)
	want(t, err, "stale_version")
	if d := must(s.Issue(ctx, b, i.Key))(t); d.ActualMinutes != nil {
		t.Fatal("guest read")
	}
	h := must(s.EstimateHistory(ctx, a, "APP"))(t)
	if len(h) != 1 || h[0].Percent != 150 || len(must(s.EstimateHistory(ctx, a, "OTHER"))(t)) > 0 {
		t.Fatal(h)
	}
	e.Likely = 40
	r = must(s.SetEstimate(ctx, a, i.Key, service.SetEstimate{Version: r.Version, Estimate: e}))(t)
	d := must(s.Issue(ctx, a, i.Key))(t)
	if d.Comparison.Delta != 15 || d.Comparison.Range != "above" || !strings.Contains(must(s.Brief(ctx, a, i.Key))(t), "Already logged 45") {
		t.Fatal(d.Comparison)
	}
	must(s.SetActual(ctx, a, i.Key, service.SetActual{Version: r.Version, Clear: true}))(t)
	if must(s.Issue(ctx, a, i.Key))(t).ActualMinutes != nil {
		t.Fatal("clear")
	}
	j := testkit.Issue(t, s, a, "APP", service.CreateIssue{})
	must(s.SetActual(ctx, a, j.Key, service.SetActual{Minutes: ptr(int32(0)), Version: j.Version}))(t)
	if d = must(s.Issue(ctx, a, j.Key))(t); d.Comparison != nil || d.ActualMinutes == nil || *d.ActualMinutes != 0 {
		t.Fatal("no estimate")
	}
}
