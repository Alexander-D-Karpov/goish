// Package markdown renders untrusted text: raw HTML never passes and images stay links.
package markdown

import (
	"bytes"
	"html/template"
	"net/url"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"go.akarpov.ru/goish/internal/domain"
)

type Link struct {
	Title  string
	Closed bool
}

// Resolver returns only issues the reader may open.
type Resolver func(refs []domain.Ref) map[string]Link

type Renderer struct {
	md     goldmark.Markdown
	policy *bluemonday.Policy
	base   *url.URL
}

func New(baseURL string) *Renderer {
	base, _ := url.Parse(baseURL)
	p := bluemonday.NewPolicy()
	p.AllowElements("p", "br", "hr", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "li", "blockquote", "pre", "code", "em", "strong", "del", "table", "thead", "tbody", "tr", "th", "td", "input", "span")
	p.AllowAttrs("href", "title", "class", "rel", "target", "data-card").OnElements("a")
	p.AllowAttrs("start").Matching(bluemonday.Integer).OnElements("ol")
	p.AllowAttrs("class").Matching(bluemonday.SpaceSeparatedTokens).OnElements("code", "li", "span")
	p.AllowAttrs("type", "checked", "disabled").OnElements("input")
	p.AllowAttrs("align").OnElements("th", "td")
	p.AllowURLSchemes("http", "https", "mailto")
	p.AllowRelativeURLs(true)
	return &Renderer{base: base, policy: p, md: goldmark.New(
		goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.Linkify, extension.TaskList),
		goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(&transformer{base}, 100))),
		goldmark.WithRendererOptions(html.WithHardWraps()),
	)}
}

var resolverKey = parser.NewContextKey()

func (r *Renderer) HTML(source string, resolve Resolver) template.HTML {
	ctx := parser.NewContext()
	if resolve != nil {
		if refs := domain.FindRefs(source); len(refs) > 0 {
			ctx.Set(resolverKey, resolve(refs))
		}
	}
	var b bytes.Buffer
	if err := r.md.Convert([]byte(source), &b, parser.WithContext(ctx)); err != nil {
		return template.HTML(template.HTMLEscapeString(source))
	}
	return template.HTML(r.policy.SanitizeBytes(b.Bytes()))
}

// Excerpt is plain text for previews and letters.
func Excerpt(source string, limit int) string {
	source = strings.NewReplacer("#", "", "*", "", "`", "", ">", "", "|", " ").Replace(source)
	return domain.Shorten(source, limit)
}

type transformer struct{ base *url.URL }

func (t *transformer) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	known, _ := pc.Get(resolverKey).(map[string]Link)
	var texts []*ast.Text
	var images []*ast.Image
	_ = ast.Walk(doc, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if !enter {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.CodeSpan, *ast.CodeBlock, *ast.FencedCodeBlock:
			return ast.WalkSkipChildren, nil
		case *ast.Image:
			images = append(images, n)
			return ast.WalkSkipChildren, nil
		case *ast.Link:
			t.mark(n, n.Destination)
			return ast.WalkSkipChildren, nil
		case *ast.AutoLink:
			t.mark(n, n.URL(reader.Source()))
		case *ast.Text:
			texts = append(texts, n)
		}
		return ast.WalkContinue, nil
	})
	for _, i := range images {
		t.image(i, reader.Source())
	}
	if len(known) > 0 {
		for _, n := range texts {
			link(n, reader.Source(), known)
		}
	}
}

// mark warns the browser about addresses outside the tracker.
func (t *transformer) mark(n ast.Node, dest []byte) {
	u, err := url.Parse(string(dest))
	if err == nil && (u.Host == "" || u.Host == t.base.Host) {
		return
	}
	n.SetAttributeString("rel", []byte("nofollow noreferrer noopener"))
	n.SetAttributeString("target", []byte("_blank"))
}

func textOf(n ast.Node, source []byte) string {
	var b strings.Builder
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			b.Write(t.Segment.Value(source))
			continue
		}
		b.WriteString(textOf(c, source))
	}
	return b.String()
}

func (t *transformer) image(i *ast.Image, source []byte) {
	l := ast.NewLink()
	l.Destination = i.Destination
	label := textOf(i, source)
	if label == "" {
		label = string(i.Destination)
	}
	l.AppendChild(l, ast.NewString([]byte(template.HTMLEscapeString(label))))
	t.mark(l, l.Destination)
	i.Parent().ReplaceChild(i.Parent(), i, l)
}

func link(n *ast.Text, source []byte, known map[string]Link) {
	seg := n.Segment
	value := string(seg.Value(source))
	parent, at := n.Parent(), 0
	var out []ast.Node
	for _, r := range domain.FindRefs(value) {
		l, ok := known[r.String()]
		if !ok {
			continue
		}
		pos := strings.Index(strings.ToUpper(value[at:]), r.String())
		if pos < 0 {
			continue
		}
		pos += at
		end := pos + len(r.String())
		if pos > at {
			out = append(out, ast.NewTextSegment(text.NewSegment(seg.Start+at, seg.Start+pos)))
		}
		a := ast.NewLink()
		a.Destination, a.Title = []byte("/i/"+r.String()), []byte(l.Title)
		class := "key"
		if l.Closed {
			class = "key closed"
		}
		a.SetAttributeString("class", []byte(class))
		a.AppendChild(a, ast.NewString([]byte(r.String())))
		out, at = append(out, a), end
	}
	if len(out) == 0 {
		return
	}
	for _, o := range out {
		parent.InsertBefore(parent, n, o)
	}
	n.Segment = text.NewSegment(seg.Start+at, seg.Stop)
}
