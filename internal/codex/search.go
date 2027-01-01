package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"go.akarpov.ru/goish/internal/domain"
)

type SearchHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Excerpt string `json:"excerpt"`
}

var issueNumber = regexp.MustCompile(`(?i)\b[a-z][a-z0-9]{0,11}-[0-9]+\b`)
var searchTerms = regexp.MustCompile(`^[\p{L}\p{N} +#-]{3,160}$`)
var searchHeaders = regexp.MustCompile(`(?m)^Title: ([^\n]*)\nURL: (https://[^\s]+)`)

// SearchQuery accepts keywords, never URLs, addresses, identifiers with separators or credentials.
func SearchQuery(q string) bool {
	if !searchTerms.MatchString(q) || issueNumber.MatchString(q) || domain.HasSecret(q) || len(strings.Fields(q)) > 18 {
		return false
	}
	for _, word := range strings.Fields(q) {
		if len(word) > 40 {
			return false
		}
	}
	return strings.TrimSpace(q) != ""
}

func (c *Client) Search(ctx context.Context, q string) ([]SearchHit, error) {
	var hits []SearchHit
	err := c.call(ctx, http.MethodPost, "/search", map[string]string{"query": q}, &hits)
	return hits, err
}

// webSearch sends one standalone query to a fixed service. No browser cookies,
// project context, arbitrary URLs or tracker credentials travel with it.
func webSearch(ctx context.Context, q string) ([]SearchHit, error) {
	if !SearchQuery(q) {
		return nil, errors.New("invalid keywords")
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "web_search_exa", "arguments": map[string]any{"query": q, "numResults": 4}}})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://mcp.exa.ai/mcp?tools=web_search_exa", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("search unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return nil, err
	}
	return parseHits(data)
}

func parseHits(data []byte) ([]SearchHit, error) {
	var hits []SearchHit
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		var msg struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		if json.Unmarshal(line, &msg) != nil || msg.Result.IsError {
			continue
		}
		for _, part := range msg.Result.Content {
			text := part.Text
			headers := searchHeaders.FindAllStringSubmatchIndex(text, 5)
			for n, h := range headers {
				end := len(text)
				if n+1 < len(headers) {
					end = headers[n+1][0]
				}
				address := text[h[4]:h[5]]
				u, err := url.Parse(address)
				if err != nil || u.Hostname() == "" || u.User != nil || domain.HasSecret(address) || len(address) > 600 {
					continue
				}
				hits = append(hits, SearchHit{domain.Shorten(text[h[2]:h[3]], 180), address, domain.Shorten(strings.TrimSpace(text[h[1]:end]), 1500)})
				if len(hits) == 4 {
					return hits, nil
				}
			}
		}
	}
	if len(hits) == 0 {
		return nil, errors.New("no verified search results")
	}
	return hits, nil
}
