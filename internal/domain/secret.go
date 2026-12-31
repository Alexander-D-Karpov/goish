package domain

import "regexp"

var (
	keys  = regexp.MustCompile(`(?i)-----BEGIN [A-Z ]*PRIVATE KEY|\b(sk|rk)-[a-z0-9_-]{16,}|\bgh[pousr]_[a-z0-9]{20,}|\bgithub_pat_[a-z0-9_]{20,}|\bgoish_(api|mcp)_[a-z0-9_-]{20,}|\bAKIA[0-9A-Z]{16}\b|\beyJ[a-z0-9_-]{10,}\.[a-z0-9_-]{10,}\.|://[^/\s:@"'${}<>]+:[^/\s@"'${}<>]{4,}@`)
	named = regexp.MustCompile(`(?i)(password|passwd|пароль|secret|token|api[ _-]?key)["']?\s*[:=]\s*["']?[^\s"']{6,}`)
	quote = regexp.MustCompile(`(?i)(password|passwd|secret|token|api_?key)["']?\s*:?[:=]\s*["'][^\s"']{8,}["']`)
)

// HasSecret finds text that looks like a password or a key and must not be remembered.
func HasSecret(s string) bool { return keys.MatchString(s) || named.MatchString(s) }

// SecretLine is softer for source code, where a variable named password is not a password.
func SecretLine(line string) bool { return keys.MatchString(line) || quote.MatchString(line) }
