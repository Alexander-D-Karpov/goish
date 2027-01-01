package triage

import (
	"embed"
	"strings"
	"text/template"

	"go.akarpov.ru/goish/internal/service"
)

//go:embed prompts/*.md
var files embed.FS

var prompts = template.Must(template.ParseFS(files, "prompts/*.md"))

// instructions joins the parts of a prompt and adds the rules of project owners.
func instructions(b *box, parts ...string) string {
	var out strings.Builder
	hosts := ""
	if b.t != nil {
		hosts = strings.Join(b.t.WebHosts, ", ")
	}
	data := struct {
		Code  string
		Web   bool
		Hosts string
	}{strings.Join(b.withCode(), ", "), b.t != nil && b.t.Search != nil, hosts}
	for _, p := range parts {
		if err := prompts.ExecuteTemplate(&out, p+".md", data); err != nil {
			panic(err)
		}
		out.WriteString("\n")
	}
	out.WriteString(rules(b.places))
	return out.String()
}

func rules(places []service.AgentPlace) string {
	var out strings.Builder
	for _, p := range places {
		if p.Rules != "" {
			out.WriteString("## Project rules of " + p.Key + "\n\n" + p.Rules + "\n\n")
		}
	}
	return out.String()
}
