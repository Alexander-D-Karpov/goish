// Package i18n uses the English text itself as the key of a translation.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

//go:embed ru.json en.json
var files embed.FS

// en holds words only for internal codes, every other phrase is its own key.
var ru, en = load("ru.json"), load("en.json")

func load(name string) map[string]string {
	b, err := files.ReadFile(name)
	if err != nil {
		panic(err)
	}
	m := map[string]string{}
	if err := json.Unmarshal(b, &m); err != nil {
		panic(err)
	}
	return m
}

// Russian is the dictionary that the browser code shares with the server.
func Russian() map[string]string { return ru }

func T(lang, key string, args ...any) string {
	words := en
	if lang == "ru" {
		words = ru
	}
	if v := words[key]; v != "" {
		key = v
	}
	if len(args) == 0 {
		return key
	}
	return fmt.Sprintf(key, args...)
}

// N picks a plural form; keys look like "%d issue|%d issues".
func N(lang, key string, n int) string {
	text := key
	if lang == "ru" && ru[key] != "" {
		text = ru[key]
	} else {
		lang = "en"
	}
	forms := strings.Split(text, "|")
	return strings.ReplaceAll(forms[min(form(lang, n), len(forms)-1)], "%d", fmt.Sprint(n))
}

func form(lang string, n int) int {
	if lang != "ru" {
		if n == 1 {
			return 0
		}
		return 1
	}
	switch {
	case n%10 == 1 && n%100 != 11:
		return 0
	case n%10 >= 2 && n%10 <= 4 && (n%100 < 12 || n%100 > 14):
		return 1
	}
	return 2
}

// Pick reads Accept-Language when the person has not chosen a language.
func Pick(chosen, accept string) string {
	if chosen == "ru" || chosen == "en" {
		return chosen
	}
	for _, part := range strings.Split(accept, ",") {
		tag := strings.ToLower(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]))
		if strings.HasPrefix(tag, "ru") {
			return "ru"
		}
		if strings.HasPrefix(tag, "en") {
			return "en"
		}
	}
	return "en"
}

var months = strings.Fields("янв. фев. мар. апр. мая июн. июл. авг. сен. окт. ноя. дек.")

// Date leaves out the year when the day is near, even across New Year.
func Date(lang string, t, now time.Time) string {
	far := t.Year() != now.Year() && t.Sub(now).Abs() > 180*24*time.Hour
	if lang == "ru" {
		s := fmt.Sprintf("%d %s", t.Day(), months[t.Month()-1])
		if far {
			s += fmt.Sprintf(" %d", t.Year())
		}
		return s
	}
	if far {
		return t.Format("2 Jan 2006")
	}
	return t.Format("2 Jan")
}

// Ago is a short relative time for feeds.
func Ago(lang string, t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return T(lang, "just now")
	case d < time.Hour:
		return N(lang, "%d min ago|%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return N(lang, "%d hour ago|%d hours ago", int(d.Hours()))
	case d < 7*24*time.Hour:
		return N(lang, "%d day ago|%d days ago", int(d.Hours()/24))
	}
	return Date(lang, t, now)
}

func unit(lang string, v float64, key string) string {
	s := strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0")
	if lang == "ru" {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s + " " + T(lang, key)
}

// Hours keeps sums comparable, it never turns them into days.
func Hours(lang string, minutes int64) string { return unit(lang, float64(minutes)/60, "h") }

// Minutes shows an estimate the way people say it: 45 min, 3 h, 2 d.
func Minutes(lang string, m int32) string {
	switch {
	case m < 60:
		return unit(lang, float64(m), "min")
	case m < 16*60:
		return unit(lang, float64(m)/60, "h")
	}
	return unit(lang, float64(m)/480, "d")
}

func Range(lang string, from, to int32) string {
	a, b := Minutes(lang, from), Minutes(lang, to)
	if a == b {
		return a
	}
	if x, y := strings.Fields(a), strings.Fields(b); x[1] == y[1] {
		return x[0] + "–" + b
	}
	return a + " – " + b
}

var fullMonths = strings.Fields("Январь Февраль Март Апрель Май Июнь Июль Август Сентябрь Октябрь Ноябрь Декабрь")

// Month names a month with its year.
func Month(lang string, t time.Time) string {
	if lang == "ru" {
		return fmt.Sprintf("%s %d", fullMonths[t.Month()-1], t.Year())
	}
	return t.Format("January 2006")
}
