package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"go.akarpov.ru/goish/internal/authn"
	"go.akarpov.ru/goish/internal/buildinfo"
	"go.akarpov.ru/goish/internal/schema"
	"go.akarpov.ru/goish/internal/service"
)

func actorOf(r *http.Request) *service.Actor { return authn.Actor(r.Context()) }

func urlEscape(s string) string { return url.QueryEscape(s) }

var pathParam = regexp.MustCompile(`\{(\w+)\}`)

type object = map[string]any

// Contract describes every registered route; the committed file must equal it.
func (a *API) Contract() (object, *schema.Set) {
	set := schema.NewSet("#/components/schemas/")
	paths := object{}
	problemRef := set.Ref(reflect.TypeFor[problem]())
	for _, r := range a.routes {
		op := object{"summary": r.summary, "operationId": operation(r), "tags": []string{tag(r.path)}}
		var list []object
		for _, m := range pathParam.FindAllStringSubmatch(r.path, -1) {
			list = append(list, object{"name": m[1], "in": "path", "required": true, "schema": object{"type": "string"}})
		}
		for _, p := range r.params {
			list = append(list, object{"name": p, "in": "query", "schema": object{"type": "string"}})
		}
		if r.method == http.MethodPost {
			list = append(list, object{"name": "Idempotency-Key", "in": "header", "schema": object{"type": "string", "format": "uuid"}, "description": "Repeat a request with the same key to get the same result"})
		}
		if r.versioned {
			list = append(list, object{"name": "If-Match", "in": "header", "required": true, "schema": object{"type": "string"}, "description": "ETag of the version you are changing"})
		}
		if len(list) > 0 {
			op["parameters"] = list
		}
		if r.in != reflect.TypeFor[none]() {
			op["requestBody"] = object{"content": object{"application/json": object{"schema": set.Input(r.in, r.versioned)}}}
		}
		ok := object{"description": "Success"}
		if r.status != http.StatusNoContent {
			ok["content"] = object{"application/json": object{"schema": set.Ref(r.out)}}
		}
		op["responses"] = object{fmt.Sprint(r.status): ok, "default": object{"description": "Problem", "content": object{"application/json": object{"schema": problemRef}}}}
		if r.browser {
			op["security"] = []object{{"session": []string{}}}
			op["description"] = "Works only from the web interface."
		}
		item, _ := paths[r.path].(object)
		if item == nil {
			item = object{}
			paths[r.path] = item
		}
		item[strings.ToLower(r.method)] = op
	}
	binary := object{"application/octet-stream": object{"schema": object{"type": "string", "format": "binary"}}}
	paths["/files"] = object{"post": object{"summary": "Upload a file before attaching it", "operationId": "postFiles", "tags": []string{"files"},
		"requestBody": object{"content": object{"multipart/form-data": object{"schema": object{"type": "object", "required": []string{"file"}, "properties": object{"file": object{"type": "string", "format": "binary"}}}}}},
		"responses":   object{"201": object{"description": "Success", "content": object{"application/json": object{"schema": set.Ref(reflect.TypeFor[service.FileView]())}}}}}}
	paths["/files/{id}"].(object)["get"] = object{"summary": "Download a file", "operationId": "getFile", "tags": []string{"files"}, "parameters": []object{{"name": "id", "in": "path", "required": true, "schema": object{"type": "string"}}}, "responses": object{"200": object{"description": "Success", "content": binary}}}
	paths["/events/ws"] = object{"get": object{"summary": "Live updates over a same-origin WebSocket with an optional since cursor", "operationId": "getEventsSocket", "tags": []string{"events"}, "responses": object{"101": object{"description": "A sequence cursor and an event in each JSON frame"}}}}
	paths["/events"] = object{"get": object{"summary": "Live updates as server-sent events", "operationId": "getEvents", "tags": []string{"events"}, "responses": object{"200": object{"description": "Kinds, IDs and versions only", "content": object{"text/event-stream": object{"schema": object{"type": "string"}}}}}}}
	doc := object{
		"openapi": "3.1.0",
		"info":    object{"title": "goish", "version": "1.0.0", "description": "Issue tracker API. Send a token in the Authorization header. Lists return items and next_cursor. Changes need If-Match with the ETag you read."},
		"servers": []object{{"url": "/api/v1"}},
		"paths":   paths, "security": []object{{"token": []string{}}, {"session": []string{}}},
		"components": object{"schemas": set.All(), "securitySchemes": object{"token": object{"type": "http", "scheme": "bearer"}, "session": object{"type": "apiKey", "in": "cookie", "name": "__Host-goish"}}},
	}
	return doc, set
}

func (a *API) OpenAPI() []byte {
	doc, _ := a.Contract()
	doc["info"].(object)["x-build"] = buildinfo.Version
	b, _ := json.Marshal(doc)
	return b
}

func tag(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if parts[0] == "projects" && len(parts) > 2 {
		return parts[2]
	}
	return parts[0]
}

func operation(r route) string {
	out := strings.ToLower(r.method)
	for _, p := range strings.FieldsFunc(r.path, func(c rune) bool { return c == '/' || c == '-' }) {
		if m := pathParam.FindStringSubmatch(p); m != nil {
			p = "By " + m[1]
		}
		for _, w := range strings.Fields(p) {
			out += strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return out
}

// Operations is a sorted list used by tests and documentation.
func (a *API) Operations() []string {
	var out []string
	for _, r := range a.routes {
		out = append(out, r.method+" "+r.path)
	}
	slices.Sort(out)
	return out
}
