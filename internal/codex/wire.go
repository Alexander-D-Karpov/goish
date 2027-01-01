// Package codex runs Codex in its own container and gives the tracker a narrow door to it.
package codex

import (
	"encoding/json"
	"errors"
	"time"
)

// Status never carries a token, a full address or a login code.
type Status struct {
	Online    bool     `json:"online"`
	Connected bool     `json:"connected"`
	Method    string   `json:"method"`
	Account   string   `json:"account"`
	Plan      string   `json:"plan"`
	Version   string   `json:"version"`
	Models    []Model  `json:"models"`
	Limits    []Window `json:"limits"`
	Running   int      `json:"running"`
	Error     string   `json:"error,omitempty"`
}

type Model struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Default bool     `json:"default"`
	Efforts []string `json:"efforts"`
}

type Window struct {
	Used     int        `json:"used_percent"`
	Minutes  int64      `json:"window_minutes"`
	ResetsAt *time.Time `json:"resets_at"`
}

type Login struct {
	ID    string `json:"id"`
	URL   string `json:"url,omitempty"`
	Code  string `json:"code,omitempty"`
	State string `json:"state" jsonschema:"waiting, done, failed or cancelled"`
	Error string `json:"error,omitempty"`
}

type Request struct {
	Images       []string        `json:"images,omitempty"`
	Instructions string          `json:"instructions"`
	Prompt       string          `json:"prompt"`
	Schema       json.RawMessage `json:"schema"`
	Model        string          `json:"model,omitempty"`
	Effort       string          `json:"effort,omitempty"`
	Seconds      int             `json:"seconds"`
}

type Result struct {
	Output    json.RawMessage `json:"output"`
	Model     string          `json:"model"`
	TokensIn  int32           `json:"tokens_in"`
	TokensOut int32           `json:"tokens_out"`
}

// Problem is the only shape of an error that leaves the Codex container.
type Problem struct {
	Code  string `json:"code"`
	Text  string `json:"text"`
	Retry int    `json:"retry_after,omitempty"`

	Reason error `json:"-"`
}

func (p *Problem) Error() string { return p.Code + ": " + p.Text }

const (
	Offline   = "offline"
	SignedOut = "signed_out"
	Quota     = "quota"
	Busy      = "busy"
	Timeout   = "timeout"
	BadModel  = "bad_model"
	Refused   = "refused"
	Failed    = "failed"
	Invalid   = "invalid_output"
)

func AsProblem(err error) *Problem {
	var p *Problem
	if errors.As(err, &p) {
		return p
	}
	return &Problem{Code: Failed, Text: "Codex did not finish the request"}
}
