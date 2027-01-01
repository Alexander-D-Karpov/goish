package domain

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	GroupBacklog  = "backlog"
	GroupTodo     = "todo"
	GroupProgress = "in_progress"
	GroupReview   = "review"
	GroupTesting  = "testing"
	GroupDone     = "done"

	IntakePending  = "pending"
	IntakeAccepted = "accepted"
	IntakeRejected = "rejected"

	TypeTask        = "task"
	TypeBug         = "bug"
	TypeFeature     = "feature"
	TypeImprovement = "improvement"
	TypeEpic        = "epic"
	TypeStory       = "story"
	TypeSubtask     = "subtask"

	SourceHuman  = "human"
	SourceAPI    = "api"
	SourceMCP    = "mcp"
	SourceCodex  = "codex"
	SourceMail   = "mail"
	SourceSystem = "system"
)

var (
	Groups      = []string{GroupBacklog, GroupTodo, GroupProgress, GroupReview, GroupTesting, GroupDone}
	WorkTypes   = []string{TypeTask, TypeBug, TypeFeature, TypeImprovement}
	Types       = []string{TypeTask, TypeBug, TypeFeature, TypeImprovement, TypeEpic, TypeStory, TypeSubtask}
	Priorities  = []string{"urgent", "high", "normal", "low", "none"}
	Severities  = []string{"minor", "major", "critical", "blocker"}
	Resolutions = []string{"completed", "fixed", "duplicate", "declined", "cannot_reproduce"}
	Confidence  = []string{"low", "medium", "high"}
	Hues        = []string{
		"coral", "ruby", "orange", "bronze", "amber", "olive",
		"lime", "green", "mint", "teal", "cyan", "sky",
		"blue", "navy", "indigo", "lavender", "violet", "plum",
		"magenta", "rose", "slate", "gray",
	}
	IdeaStates = []string{"new", "considering", "later", "done", "archived"}

	projectKey = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,11}$`)
)

type Role int

const (
	RoleNone Role = iota
	RoleGuest
	RoleReporter
	RoleMember
	RoleMaintainer
	RoleOwner
)

func (r Role) String() string {
	return [...]string{"none", "guest", "reporter", "member", "maintainer", "owner"}[r]
}

func ParseRole(s string) Role {
	return Role(max(slices.Index([]string{"none", "guest", "reporter", "member", "maintainer", "owner"}, s), 0))
}

func ValidKey(key string) bool { return projectKey.MatchString(key) }

func In(set []string, v string) bool { return slices.Contains(set, v) }

func Title(field, s string) (string, error) {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "", Invalid(field, "Enter a title")
	}
	if utf8.RuneCountInString(s) > 200 {
		return "", Invalid(field, "The title is longer than 200 characters")
	}
	return s, nil
}

func Text(field, s string, limit int) (string, error) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return "", Invalid(field, "The text contains invalid characters")
	}
	if len(s) > limit {
		return "", Invalid(field, "The text is longer than %d KB", limit/1024)
	}
	return s, nil
}

func Shorten(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	r := []rune(s)[:limit-1]
	if i := strings.LastIndexFunc(string(r), unicode.IsSpace); i > limit/2 {
		return string(r)[:i] + "…"
	}
	return string(r) + "…"
}

func ParseDate(field, s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return nil, Invalid(field, "Use a date like 2026-12-31")
	}
	return &t, nil
}

func Location(tz string) *time.Location {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}

// Opt tells an absent JSON field from an explicit null.
type Opt[T any] struct {
	Set   bool
	Value *T
}

func Some[T any](v T) Opt[T] { return Opt[T]{Set: true, Value: &v} }

func (o *Opt[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if bytes.Equal(b, []byte("null")) {
		o.Value = nil
		return nil
	}
	return json.Unmarshal(b, &o.Value)
}

func (o Opt[T]) MarshalJSON() ([]byte, error) { return json.Marshal(o.Value) }

func (o Opt[T]) IsZero() bool { return !o.Set }

type Estimate struct {
	Scope      string `json:"scope"`
	Min        int32  `json:"min_minutes"`
	Likely     int32  `json:"likely_minutes"`
	Max        int32  `json:"max_minutes"`
	Confidence string `json:"confidence"`
	Reason     string `json:"reason"`
}

func (e *Estimate) Validate() error {
	if e.Scope == "" {
		e.Scope = "delivery"
	}
	if e.Confidence == "" {
		e.Confidence = "medium"
	}
	switch {
	case !In([]string{"delivery", "investigation"}, e.Scope):
		return Invalid("scope", "Choose delivery or investigation")
	case !In(Confidence, e.Confidence):
		return Invalid("confidence", "Choose low, medium or high")
	case e.Min <= 0 || e.Min > e.Likely || e.Likely > e.Max || e.Max > 60*24*365:
		return Invalid("estimate", "The estimate must grow from minimum to likely to maximum")
	case len(e.Reason) > 2000:
		return Invalid("reason", "The text is longer than %d KB", 2)
	}
	return nil
}
