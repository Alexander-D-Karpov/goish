package mcpserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"go.akarpov.ru/goish/internal/buildinfo"
)

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// Stdio repeats the tools of a remote tracker for programs that only know standard input and output.
func Stdio(ctx context.Context, base, token string, local mcp.Transport) error {
	if token == "" {
		return errors.New("set GOISH_TOKEN to a token of the MCP kind")
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "goish-stdio", Version: buildinfo.Version}, nil)
	remote, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: base + "/mcp", HTTPClient: &http.Client{Transport: bearer{token}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		return err
	}
	defer remote.Close()
	server := mcp.NewServer(&mcp.Implementation{Name: "goish", Version: buildinfo.Version}, &mcp.ServerOptions{Instructions: instructions, Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}})
	for t, err := range remote.Tools(ctx, nil) {
		if err != nil {
			return err
		}
		server.AddTool(t, func(ctx context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return remote.CallTool(ctx, &mcp.CallToolParams{Name: r.Params.Name, Arguments: r.Params.Arguments})
		})
	}
	return server.Run(ctx, local)
}
