package web

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
)

type endpoint struct {
	Method, Path, Summary string
}

type apiGroup struct {
	Name  string
	Items []endpoint
}

type reference struct {
	Sections []apiGroup
	Base     string
}

var methods = []string{"get", "post", "put", "patch", "delete"}

// reference turns the contract into a short list that people can read.
func (s *Web) reference() reference {
	s.refOnce.Do(func() {
		var doc struct {
			Paths map[string]map[string]json.RawMessage `json:"paths"`
		}
		_ = json.Unmarshal(s.api.OpenAPI(), &doc)
		groups := map[string][]endpoint{}
		for path, ops := range doc.Paths {
			name, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(path, "/api/v1"), "/"), "/")
			for _, m := range methods {
				var op struct {
					Summary string `json:"summary"`
				}
				if raw, ok := ops[m]; ok && json.Unmarshal(raw, &op) == nil {
					groups[name] = append(groups[name], endpoint{Method: strings.ToUpper(m), Path: path, Summary: op.Summary})
				}
			}
		}
		s.ref.Base = s.svc.BaseURL()
		for name, list := range groups {
			slices.SortFunc(list, func(a, b endpoint) int { return strings.Compare(a.Path+a.Method, b.Path+b.Method) })
			s.ref.Sections = append(s.ref.Sections, apiGroup{name, list})
		}
		slices.SortFunc(s.ref.Sections, func(a, b apiGroup) int { return strings.Compare(a.Name, b.Name) })
	})
	return s.ref
}

type docsCache struct {
	refOnce sync.Once
	ref     reference
}
