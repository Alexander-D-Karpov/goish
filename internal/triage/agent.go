package triage

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"go.akarpov.ru/goish/internal/codex"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/metrics"
	"go.akarpov.ru/goish/internal/service"
)

const (
	maxSteps    = 8
	maxLooks    = 5
	maxPrompt   = 400 << 10
	maxFindings = 240 << 10
	maxTokens   = 400_000
	callSeconds = 180
	runTime     = 9 * time.Minute
	maxBusy     = 12
)

type look struct {
	Tool    string `json:"tool"`
	Project string `json:"project"`
	Query   string `json:"query"`
	Path    string `json:"path"`
	From    int    `json:"from"`
	To      int    `json:"to"`
}

type move struct {
	Note   string          `json:"note"`
	Look   []look          `json:"look"`
	Answer json.RawMessage `json:"answer"`
}

// finding goes back to the agent together with the request that led to it.
type finding struct {
	Look   look   `json:"look"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

// envelope wraps the schema of a result, so one conversation can hold requests and the final answer.
func envelope(schema json.RawMessage, tools []string) json.RawMessage {
	text, number := map[string]any{"type": "string"}, map[string]any{"type": "integer"}
	b, _ := json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "required": []string{"note", "look", "answer"}, "properties": map[string]any{
		"note": text,
		"look": map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"tool", "project", "query", "path", "from", "to"},
			"properties": map[string]any{"tool": map[string]any{"type": "string", "enum": tools}, "project": text, "query": text, "path": text, "from": number, "to": number}}},
		"answer": map[string]any{"anyOf": []any{schema, map[string]any{"type": "null"}}},
	}})
	return strict(b)
}

// strict drops limits that the provider rejects; the server checks them again anyway.
func strict(schema json.RawMessage) json.RawMessage {
	var v any
	if json.Unmarshal(schema, &v) != nil {
		return schema
	}
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for _, k := range []string{"maxLength", "maxItems", "$schema", "title"} {
				if _, nested := v[k].(map[string]any); !nested {
					delete(v, k)
				}
			}
			for _, c := range v {
				walk(c)
			}
		case []any:
			for _, c := range v {
				walk(c)
			}
		}
	}
	walk(v)
	b, _ := json.Marshal(v)
	return b
}

// task is one question for the agent together with everything it may look at.
type task struct {
	run      *service.Run
	box      *box
	settings service.CodexSettings
	system   string
	data     map[string]any
	schema   json.RawMessage
	check    func(json.RawMessage) error
}

// think lets the agent look around step by step until it gives an answer that passes the check.
func (t *Triager) think(ctx context.Context, w task) error {
	ctx, cancel := context.WithTimeout(ctx, runTime)
	defer cancel()
	start, _ := json.MarshalIndent(w.data, "", " ")
	if len(start) > maxPrompt {
		return &codex.Problem{Code: codex.Failed, Text: "There is too much text for one request"}
	}
	var past strings.Builder
	complaint, bad, spent := "", 0, w.run.TokensIn+w.run.TokensOut
	schema := envelope(w.schema, w.box.tools())
	for step := 1; ; step++ {
		last := step >= maxSteps || past.Len() > maxFindings || w.run.TokensIn+w.run.TokensOut-spent > maxTokens || bad > 0
		prompt := "data:\n" + string(start)
		if past.Len() > 0 {
			prompt += "\n\nfindings:\n" + past.String()
		}
		if last {
			prompt += "\n\nsteps_left: 0. Give the answer now with an empty \"look\"."
		} else {
			prompt += "\n\nsteps_left: " + itoa(maxSteps-step)
		}
		m, err := t.move(ctx, w, codex.Request{Instructions: w.system, Prompt: prompt + complaint, Schema: schema, Model: w.settings.Model, Effort: w.settings.Effort, Seconds: callSeconds})
		if err == nil && len(m.Look) > 0 && !last {
			for _, l := range m.Look[:min(len(m.Look), maxLooks)] {
				b, _ := json.Marshal(w.box.look(ctx, w.run, l))
				past.Write(append(b, '\n'))
			}
			continue
		}
		if err == nil {
			if err = w.check(m.Answer); err == nil {
				return nil
			}
			err = &codex.Problem{Code: codex.Invalid, Text: "Codex returned an answer that breaks the rules", Reason: err}
		}
		if codex.AsProblem(err).Code != codex.Invalid {
			return err
		}
		if bad++; bad > 1 {
			return err
		}
		complaint = "\n\nYour previous answer broke the rules: " + domain.Shorten(reason(err), 300) + ". Answer again."
	}
}

func reason(err error) string {
	if p := codex.AsProblem(err); p.Reason != nil {
		return p.Reason.Error()
	}
	return err.Error()
}

// ask is for work that needs nothing but the text itself: one answer, one more try when it breaks the rules.
func (t *Triager) ask(ctx context.Context, w task) error {
	start, _ := json.MarshalIndent(w.data, "", " ")
	prompt, bad := "data:\n"+string(start), error(nil)
	for range 2 {
		res, err := t.call(ctx, w, codex.Request{Instructions: w.system, Prompt: prompt, Schema: strict(w.schema), Model: w.settings.Model, Effort: w.settings.Effort, Seconds: callSeconds}, func(json.RawMessage) (string, error) { return "", nil })
		if err != nil && codex.AsProblem(err).Code != codex.Invalid {
			return err
		}
		if err == nil {
			if err = w.check(res); err == nil {
				return nil
			}
		}
		bad = err
		prompt += "\n\nYour previous answer broke the rules: " + domain.Shorten(reason(err), 300) + ". Answer again."
	}
	return &codex.Problem{Code: codex.Invalid, Text: "Codex returned an answer that breaks the rules", Reason: bad}
}

func (t *Triager) move(ctx context.Context, w task, r codex.Request) (move, error) {
	var m move
	_, err := t.call(ctx, w, r, func(raw json.RawMessage) (string, error) {
		if err := json.Unmarshal(raw, &m); err != nil {
			return "", err
		}
		return m.Note, nil
	})
	return m, err
}

// call asks once and shows the thought while it lasts; a taken slot is worth a short wait.
func (t *Triager) call(ctx context.Context, w task, r codex.Request, read func(json.RawMessage) (string, error)) (json.RawMessage, error) {
	at := time.Now()
	show, err := w.run.Step(ctx, "think", "", false)
	if err != nil {
		return nil, err
	}
	r.Images = w.box.images
	var res codex.Result
	for range maxBusy {
		if res, err = t.run.Run(ctx, r); err == nil || codex.AsProblem(err).Code != codex.Busy {
			break
		}
		select {
		case <-time.After(t.pause):
		case <-ctx.Done():
		}
	}
	metrics.Phases.WithLabelValues("codex").Observe(time.Since(at).Seconds())
	metrics.Tokens.WithLabelValues("input").Add(float64(res.TokensIn))
	metrics.Tokens.WithLabelValues("output").Add(float64(res.TokensOut))
	if spend := w.run.Spend(ctx, res.TokensIn, res.TokensOut); err == nil {
		err = spend
	}
	note := ""
	if err == nil {
		if note, err = read(res.Output); err != nil {
			err = &codex.Problem{Code: codex.Invalid, Text: "The answer is not valid JSON", Reason: err}
		}
	}
	if note = strings.TrimSpace(note); domain.HasSecret(note) {
		note = ""
	}
	if end := show.End(ctx, note, 0, err == nil); err == nil {
		err = end
	}
	return res.Output, err
}

// used maps short names of memory entries back to real ones and drops invented ones.
func (b *box) used(names []string) []string {
	out := []string{}
	for _, n := range names {
		if id, ok := b.memory[n]; ok && !slices.Contains(out, id.String()) {
			out = append(out, id.String())
		}
	}
	return out
}
