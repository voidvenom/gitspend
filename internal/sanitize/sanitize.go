// Package sanitize provides pure-Go terminal control-sequence and Markdown cell sanitizers.
package sanitize

import (
	"strings"
	"unicode"
)

type termState uint8

const (
	stateNormal termState = iota
	stateESC
	stateESCInter
	stateCSI
	stateString
	stateStringESC
)

var markdownCellReplacer = strings.NewReplacer(
	`\`, `\\`,
	`|`, `\|`,
	`<`, `&lt;`,
	`>`, `&gt;`,
	"`", `'`,
	`[`, `\[`,
	`]`, `\]`,
	`(`, `\(`,
	`)`, `\)`,
	`!`, `\!`,
)

// Terminal strips ANSI/ECMA-48 escape sequences, control characters, BiDi overrides,
// and collapses line breaks/tabs into spaces so untrusted metadata renders safely on one line.
func Terminal(s string) string {
	if s == "" {
		return ""
	}

	var b strings.Builder
	b.Grow(len(s))

	state := stateNormal

	for _, r := range s {
		switch state {
		case stateNormal:
			state = handleNormalRune(&b, r)
		case stateESC:
			state = handleESCRune(&b, r)
		case stateESCInter:
			state = handleESCInterRune(r)
		case stateCSI:
			state = handleCSIRune(&b, r)
		case stateString:
			state = handleStringRune(r)
		case stateStringESC:
			state = handleStringESCRune(r)
		}
	}

	return strings.TrimSpace(b.String())
}

// MarkdownCodeSpan sanitizes text for safe inclusion inside an inline Markdown backtick span.
func MarkdownCodeSpan(s string) string {
	return strings.ReplaceAll(Terminal(s), "`", "'")
}

// MarkdownCell sanitizes untrusted metadata for Markdown table cells and prose items.
func MarkdownCell(s string) string {
	return markdownCellReplacer.Replace(Terminal(s))
}

func handleNormalRune(b *strings.Builder, r rune) termState {
	switch {
	case r == '\x1b':
		return stateESC
	case r == '\u009b':
		return stateCSI
	case isC1StringIntroducer(r):
		return stateString
	case r == '\n' || r == '\r' || r == '\t':
		b.WriteByte(' ')
		return stateNormal
	case isDisallowedRune(r):
		return stateNormal
	default:
		b.WriteRune(r)
		return stateNormal
	}
}

func handleESCRune(b *strings.Builder, r rune) termState {
	switch {
	case r == '[':
		return stateCSI
	case isESCStringIntroducer(r):
		return stateString
	case r >= 0x20 && r <= 0x2f:
		return stateESCInter
	case r >= 0x30 && r <= 0x7e:
		return stateNormal
	case r == '\x1b':
		return stateESC
	default:
		return handleNormalRune(b, r)
	}
}

func handleESCInterRune(r rune) termState {
	switch {
	case r >= 0x20 && r <= 0x2f:
		return stateESCInter
	case r >= 0x30 && r <= 0x7e:
		return stateNormal
	case r == '\x1b':
		return stateESC
	default:
		return stateNormal
	}
}

func handleCSIRune(b *strings.Builder, r rune) termState {
	switch {
	case r >= 0x20 && r <= 0x3f:
		return stateCSI
	case r >= 0x40 && r <= 0x7e:
		return stateNormal
	case r == '\x1b':
		return stateESC
	default:
		return handleNormalRune(b, r)
	}
}

func handleStringRune(r rune) termState {
	switch r {
	case '\x07', '\u009c':
		return stateNormal
	case '\x1b':
		return stateStringESC
	default:
		return stateString
	}
}

func handleStringESCRune(r rune) termState {
	switch r {
	case '\\':
		return stateNormal
	case '\x1b':
		return stateStringESC
	default:
		return stateString
	}
}

func isESCStringIntroducer(r rune) bool {
	switch r {
	case ']', 'P', 'X', '^', '_':
		return true
	default:
		return false
	}
}

func isC1StringIntroducer(r rune) bool {
	switch r {
	case '\u0090', '\u0098', '\u009d', '\u009e', '\u009f':
		return true
	default:
		return false
	}
}

func isDisallowedRune(r rune) bool {
	if unicode.IsControl(r) {
		return true
	}

	switch {
	case r == '\u2028', r == '\u2029':
		return true
	case r == '\u061c', r == '\u200e', r == '\u200f':
		return true
	case r >= '\u202a' && r <= '\u202e':
		return true
	case r >= '\u2066' && r <= '\u2069':
		return true
	default:
		return false
	}
}
