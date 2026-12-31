package web

import (
	"bytes"
	"embed"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/i18n"
	"go.akarpov.ru/goish/internal/markdown"
	"go.akarpov.ru/goish/internal/service"
)

//go:embed og/*.ttf
var ogFonts embed.FS

const (
	ogWidth  = 1200
	ogHeight = 630
	ogEdge   = 72
)

var loadFaces = sync.OnceValue(func() map[string]*opentype.Font {
	out := map[string]*opentype.Font{}
	for _, n := range []string{"text", "bold", "mono"} {
		b, err := ogFonts.ReadFile("og/" + n + ".ttf")
		if err != nil {
			panic(err)
		}
		if out[n], err = opentype.Parse(b); err != nil {
			panic(err)
		}
	}
	return out
})

func face(name string, size float64) font.Face {
	f, _ := opentype.NewFace(loadFaces()[name], &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	return f
}

var hueColors = map[string]color.RGBA{"coral": {197, 116, 96, 255}, "amber": {176, 136, 74, 255}, "olive": {139, 146, 84, 255}, "green": {92, 154, 112, 255}, "teal": {74, 153, 155, 255}, "blue": {91, 143, 187, 255}, "indigo": {121, 133, 195, 255}, "violet": {155, 124, 181, 255}, "rose": {190, 112, 146, 255}, "gray": {128, 135, 147, 255}}

type picture struct {
	Stub  string
	Hue   string
	Title string
	Line  string
}

func say(img draw.Image, f font.Face, c color.Color, x, y int, s string) int {
	d := &font.Drawer{Dst: img, Src: image.NewUniform(c), Face: f, Dot: fixed.P(x, y)}
	d.DrawString(s)
	return d.Dot.X.Round()
}

// wrap breaks long words too, because titles may contain identifiers.
func wrap(f font.Face, s string, width, limit int) []string {
	var lines []string
	line := ""
	fits := func(s string) bool { return font.MeasureString(f, s).Round() <= width }
	for _, w := range strings.Fields(s) {
		for !fits(w) {
			r := []rune(w)
			n := len(r) - 1
			for n > 1 && !fits(string(r[:n])) {
				n--
			}
			if line != "" {
				lines, line = append(lines, line), ""
			}
			lines, w = append(lines, string(r[:n])), string(r[n:])
		}
		next := strings.TrimSpace(line + " " + w)
		if line != "" && !fits(next) {
			lines, next = append(lines, line), w
		}
		line = next
	}
	if line != "" {
		lines = append(lines, line)
	}
	if len(lines) > limit {
		lines = lines[:limit]
		last := []rune(lines[limit-1])
		for len(last) > 0 && !fits(string(last)+"…") {
			last = last[:len(last)-1]
		}
		lines[limit-1] = strings.TrimSpace(string(last)) + "…"
	}
	return lines
}

func paint(p picture) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, ogWidth, ogHeight))
	fill := func(r image.Rectangle, c color.Color) {
		draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src)
	}
	ink, muted, hue := color.RGBA{220, 223, 228, 255}, color.RGBA{145, 151, 162, 255}, hueColors[p.Hue]
	if hue.A == 0 {
		hue = hueColors["indigo"]
	}
	fill(img.Bounds(), color.RGBA{19, 20, 23, 255})
	fill(image.Rect(0, 0, 14, ogHeight), hue)
	x := ogEdge
	if p.Stub != "" {
		f := face("mono", 44)
		w := font.MeasureString(f, p.Stub).Round()
		fill(image.Rect(ogEdge, 72, ogEdge+w+44, 144), color.RGBA{37, 40, 46, 255})
		say(img, f, hue, ogEdge+22, 124, p.Stub)
		x = ogEdge + w + 72
	}
	say(img, face("text", 32), muted, x, 120, p.Line)
	title := face("bold", 66)
	lines := wrap(title, p.Title, ogWidth-2*ogEdge, 4)
	for i, l := range lines {
		say(img, title, ink, ogEdge, 260+i*84, l)
	}
	say(img, face("mono", 34), muted, ogEdge, ogHeight-60, "goish")
	var b bytes.Buffer
	err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, img)
	return b.Bytes(), err
}

// preview draws only what a guest may read; everything else gets the same neutral card.
func (s *Web) preview(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSuffix(r.PathValue("name"), ".png")
	p := picture{Title: "Issues, boards and ideas", Hue: "indigo"}
	guest := service.Guest()
	switch r.PathValue("kind") {
	case "p":
		if v, err := s.svc.ProjectView(r.Context(), guest, strings.ToUpper(name)); err == nil {
			p = picture{Stub: v.Key, Hue: v.Hue, Title: v.Name, Line: domain.Shorten(markdown.Excerpt(v.Description, 60), 60)}
		}
	case "i":
		if c, err := s.svc.Card(r.Context(), guest, name); err == nil {
			state := pick(groupNames)(c.Group)
			if c.Intake == domain.IntakePending {
				state = "On triage"
			}
			p = picture{Stub: c.Key(), Hue: c.Hue, Title: c.Title, Line: i18n.T("en", state)}
			if c.Severity != nil {
				p.Line += ", " + strings.ToLower(severityNames[*c.Severity])
			}
		}
	}
	b, err := paint(p)
	if err != nil {
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=600")
	_, _ = w.Write(b)
}
