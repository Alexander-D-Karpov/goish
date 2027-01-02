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
	"go.akarpov.ru/goish/internal/markdown"
	"go.akarpov.ru/goish/internal/service"
	xdraw "golang.org/x/image/draw"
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

var hueColors = map[string]color.RGBA{
	"coral":    {0xff, 0x84, 0x78, 255},
	"ruby":     {0xdf, 0x42, 0x6b, 255},
	"orange":   {0xff, 0x92, 0x2f, 255},
	"bronze":   {0xbc, 0x82, 0x54, 255},
	"amber":    {0xf4, 0xbe, 0x34, 255},
	"olive":    {0xa6, 0xad, 0x4b, 255},
	"lime":     {0xb9, 0xe9, 0x4c, 255},
	"green":    {0x45, 0xba, 0x71, 255},
	"mint":     {0x7c, 0xe0, 0xba, 255},
	"teal":     {0x17, 0xad, 0xa4, 255},
	"cyan":     {0x31, 0xd2, 0xed, 255},
	"sky":      {0x79, 0xc1, 0xfa, 255},
	"blue":     {0x41, 0x8b, 0xf2, 255},
	"navy":     {0x62, 0x6d, 0xac, 255},
	"indigo":   {0x85, 0x7a, 0xff, 255},
	"lavender": {0xc8, 0xac, 0xff, 255},
	"violet":   {0xb4, 0x64, 0xee, 255},
	"plum":     {0xb7, 0x6b, 0x99, 255},
	"magenta":  {0xe5, 0x53, 0xc9, 255},
	"rose":     {0xff, 0x91, 0xbc, 255},
	"slate":    {0x93, 0xac, 0xb8, 255},
	"gray":     {0x93, 0x99, 0xa5, 255},
}

type picture struct {
	Issue bool
	Logo  []byte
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
	if p.Issue {
		// A messenger can retain this image long after an issue has changed.
		fill(image.Rect(0, 0, ogWidth, ogHeight), color.RGBA{19, 20, 23, 255})
		fill(image.Rect(ogEdge, ogHeight-85, ogEdge+100, ogHeight-75), hue)
		x := ogEdge
		if icon, err := png.Decode(bytes.NewReader(p.Logo)); err == nil {
			xdraw.CatmullRom.Scale(img, image.Rect(x, 78, x+84, 162), icon, icon.Bounds(), draw.Over, nil)
			x += 112
		}
		project := face("bold", 52)
		lines := wrap(project, p.Title, ogWidth-ogEdge-x, 2)
		for i, l := range lines {
			say(img, project, ink, x, 138+i*62, l)
		}
		size := float64(164)
		f := face("mono", size)
		if width := font.MeasureString(f, p.Stub).Round(); width > ogWidth-2*ogEdge {
			f = face("mono", size*float64(ogWidth-2*ogEdge)/float64(width))
		}
		say(img, f, hue, ogEdge, 409, p.Stub)
		say(img, face("mono", 34), muted, ogWidth-ogEdge-108, 552, "goish")
	} else {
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
	}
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
			logo, _, _ := s.svc.Logo(r.Context(), guest, c.Project)
			p = picture{Issue: true, Stub: c.Key(), Hue: c.Hue, Title: c.ProjectName, Logo: logo}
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
