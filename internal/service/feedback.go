package service

import (
	"context"
	"strings"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

// ReviseIssue pairs positional answers with the exact draft the editor saw.
type ReviseIssue struct {
	Version       int64    `json:"version"`
	Revision      int32    `json:"revision"`
	Message       string   `json:"message,omitempty"`
	Answers       []string `json:"answers,omitempty"`
	ConfirmPublic bool     `json:"confirm_public,omitempty"`
}

type QuestionAnswer struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

type RevisionRequest struct {
	Version int64            `json:"version"`
	Message string           `json:"message,omitempty"`
	Answers []QuestionAnswer `json:"answers,omitempty"`
	Open    []string         `json:"open,omitempty"`
}

func (in ReviseIssue) resolve(an db.Analysis) (RevisionRequest, error) {
	r := RevisionRequest{Version: in.Version}
	qs := decode[domain.Draft](an.Result).Questions
	if in.Revision != an.Revision || len(in.Answers) > len(qs) {
		return r, domain.Conflict("changed_since", "The questions have changed. Refresh the page.")
	}
	var err error
	if r.Message, err = domain.Text("message", strings.TrimSpace(in.Message), 8192); err != nil {
		return r, err
	}
	for n, q := range qs {
		if n >= len(in.Answers) || strings.TrimSpace(in.Answers[n]) == "" {
			r.Open = append(r.Open, q)
			continue
		}
		answer, err := domain.Text("answers", strings.TrimSpace(in.Answers[n]), 8192)
		if err != nil {
			return r, err
		}
		r.Answers = append(r.Answers, QuestionAnswer{q, answer})
	}
	if len(r.Answers) == 0 && r.Message == "" {
		return r, domain.Invalid("message", "Answer a question or describe what to change")
	}
	return r, nil
}

func (s *Service) ReviseAnalysis(ctx context.Context, a *Actor, ref string, in ReviseIssue) (IssueRef, error) {
	return run(ctx, s, a, "revise_analysis", ref, func(tx *Tx) (IssueRef, error) {
		if in.Version < 1 {
			return IssueRef{}, domain.ErrPrecondition
		}
		i, x, err := tx.lock(ctx, ref, RunAnalysis, in.Version)
		if err != nil {
			return IssueRef{}, err
		}
		if err = x.check(EditIssue); err != nil {
			return IssueRef{}, err
		}
		if x.Project.Visibility == "public" && !in.ConfirmPublic {
			return IssueRef{}, domain.Invalid("confirm_public", "Confirm that your answers may appear in the public issue")
		}
		if i.AnalysisState == "queued" || i.AnalysisState == "running" || i.AnalysisState == "paused" {
			return IssueRef{}, domain.Conflict("analysis_busy", "Codex is already working on this issue")
		}
		an, err := tx.LatestAnalysis(ctx, i.ID)
		if err != nil {
			return IssueRef{}, translate(err)
		}
		req, err := in.resolve(an)
		if err != nil {
			return IssueRef{}, err
		}
		return tx.startRequested(ctx, i, x, raw(req))
	})
}
