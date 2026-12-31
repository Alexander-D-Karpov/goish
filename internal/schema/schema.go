// Package schema derives JSON Schema from Go types for OpenAPI and MCP.
package schema

import (
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

func nullable(s *jsonschema.Schema) *jsonschema.Schema {
	c := *s
	c.Types, c.Type = []string{"null", s.Type}, ""
	return &c
}

func scalars() map[reflect.Type]*jsonschema.Schema {
	id := &jsonschema.Schema{Type: "string", Format: "uuid"}
	at := &jsonschema.Schema{Type: "string", Format: "date-time"}
	text := &jsonschema.Schema{Type: "string"}
	number := &jsonschema.Schema{Type: "integer"}
	return map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[uuid.UUID](): id, reflect.TypeFor[*uuid.UUID](): nullable(id), reflect.TypeFor[time.Time](): at, reflect.TypeFor[*time.Time](): nullable(at),
		reflect.TypeFor[json.RawMessage](): {}, reflect.TypeFor[domain.Opt[string]](): nullable(text), reflect.TypeFor[domain.Opt[int32]](): nullable(number), reflect.TypeFor[domain.Opt[uuid.UUID]](): nullable(id),
	}
}

// Inline returns one self-contained schema, the shape MCP tools need.
func Inline[T any]() *jsonschema.Schema {
	s, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: scalars()})
	if err != nil {
		panic(err)
	}
	extra(reflect.TypeFor[T](), s)
	return s
}

// extra adds fields that custom JSON encoders of cards write.
func extra(t reflect.Type, s *jsonschema.Schema) {
	if t != reflect.TypeFor[service.Card]() && t != reflect.TypeFor[service.Detail]() {
		return
	}
	s.Properties["key"], s.Properties["parent"] = &jsonschema.Schema{Type: "string"}, &jsonschema.Schema{Type: "string"}
	s.Required = append(s.Required, "key")
}

// Set collects named types and refers to them instead of repeating their fields.
type Set struct {
	prefix string
	types  map[reflect.Type]string
	names  map[string]*jsonschema.Schema
}

func NewSet(prefix string) *Set {
	return &Set{prefix, map[reflect.Type]string{}, map[string]*jsonschema.Schema{}}
}

func (s *Set) All() map[string]*jsonschema.Schema { return s.names }

func base(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	return t
}

func name(t reflect.Type) string {
	n := t.Name()
	if at := strings.IndexByte(n, '['); at >= 0 {
		inner := n[at+1 : len(n)-1]
		n = inner[strings.LastIndexByte(inner, '.')+1:] + n[:at]
	}
	return strings.ToUpper(n[:1]) + n[1:]
}

func (s *Set) known(t reflect.Type) bool {
	_, ok := scalars()[t]
	return ok
}

// add walks the fields first, so every nested type already has its own name.
func (s *Set) add(t reflect.Type) {
	t = base(t)
	if t.Kind() != reflect.Struct || s.known(t) || s.types[t] != "" {
		return
	}
	if t.Name() != "" {
		n := name(t)
		for s.names[n] != nil {
			n += "Item"
		}
		s.types[t], s.names[n] = n, &jsonschema.Schema{}
	}
	for i := range t.NumField() {
		if f := t.Field(i); f.IsExported() && f.Tag.Get("json") != "-" {
			if f.Anonymous {
				for j := range base(f.Type).NumField() {
					if g := base(f.Type).Field(j); g.IsExported() && g.Tag.Get("json") != "-" {
						s.add(g.Type)
					}
				}
				continue
			}
			s.add(f.Type)
		}
	}
	if n := s.types[t]; n != "" {
		s.names[n] = s.build(t)
	}
}

func (s *Set) options(skip reflect.Type) *jsonschema.ForOptions {
	m := scalars()
	flat := map[reflect.Type]bool{skip: true}
	if skip.Kind() == reflect.Struct {
		for i := range skip.NumField() {
			if f := skip.Field(i); f.Anonymous {
				flat[base(f.Type)] = true
			}
		}
	}
	for t, n := range s.types {
		if !flat[t] {
			m[t] = &jsonschema.Schema{Ref: s.prefix + n}
			m[reflect.PointerTo(t)] = &jsonschema.Schema{Ref: s.prefix + n}
		}
	}
	return &jsonschema.ForOptions{TypeSchemas: m, IgnoreInvalidTypes: true}
}

func (s *Set) build(t reflect.Type) *jsonschema.Schema {
	out, err := jsonschema.ForType(t, s.options(t))
	if err != nil {
		panic(t.String() + ": " + err.Error())
	}
	extra(t, out)
	return out
}

func (s *Set) Ref(t reflect.Type) *jsonschema.Schema {
	s.add(t)
	if n := s.types[t]; n != "" {
		return &jsonschema.Schema{Ref: s.prefix + n}
	}
	return s.build(t)
}

// Input hides the version from bodies that take it from the If-Match header.
func (s *Set) Input(t reflect.Type, versioned bool) *jsonschema.Schema {
	if !versioned {
		return s.Ref(t)
	}
	s.add(t)
	out := s.build(t)
	delete(out.Properties, "version")
	out.PropertyOrder = nil
	out.Required = without(out.Required, "version")
	if n := s.types[t]; n != "" {
		s.names[n] = out
		return &jsonschema.Schema{Ref: s.prefix + n}
	}
	return out
}

func without(in []string, drop string) []string {
	var out []string
	for _, v := range in {
		if v != drop {
			out = append(out, v)
		}
	}
	return out
}
