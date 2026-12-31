// Package api holds the public contracts: OpenAPI and the schemas of Codex answers.
package api

import (
	_ "embed"
	"encoding/json"
)

var (
	//go:embed schemas/triage-v1.json
	Triage json.RawMessage
	//go:embed schemas/code-note-v1.json
	Note json.RawMessage
	//go:embed schemas/decomposition-v1.json
	Plan json.RawMessage
	//go:embed schemas/chat-v1.json
	Chat json.RawMessage
	//go:embed schemas/memory-v1.json
	Memory json.RawMessage
)
