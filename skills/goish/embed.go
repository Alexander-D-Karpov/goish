// Package goish embeds the instructions shipped with this release.
package goish

import _ "embed"

//go:embed SKILL.md
var Instructions string
