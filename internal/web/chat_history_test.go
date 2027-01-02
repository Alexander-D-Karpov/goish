package web

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.akarpov.ru/goish/internal/db"
)

func TestAgentChatsCollapsed(t *testing.T) {
	assets, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("").Funcs(functions("en", assets, time.Now)).ParseFS(templateFS, "templates/*.html"))
	agent := db.ChatThread{ID: uuid.New(), Title: "Agent only"}
	var html strings.Builder
	v := View{Data: chatData{Threads: []db.ChatThread{{ID: uuid.New(), Title: "Personal only"}}, AgentThreads: []db.ChatThread{agent}, Thread: &agent}}
	if err := tmpl.ExecuteTemplate(&html, "chat-list", v); err != nil {
		t.Fatal(err)
	}
	personal, hidden, found := strings.Cut(html.String(), `<details class="agent-chats">`)
	if !found || !strings.Contains(personal, "Personal only") || strings.Contains(personal, "Agent only") || !strings.Contains(hidden, "Agent only") || !strings.Contains(hidden, `aria-current="page"`) {
		t.Fatal(html.String())
	}
}
