package sanitize

import (
	"strings"
	"testing"
)

func TestTerminal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "plain utf8", in: "feat/日本語-🚀", want: "feat/日本語-🚀"},
		{name: "csi sgr and clear", in: "\x1b[2J\x1b[31mrepo\x1b[0m", want: "repo"},
		{name: "csi non-letter final", in: "\x1b[1;2~foo\x1b[200@bar\x1b[1`baz\x1b[1|qux", want: "foobarbazqux"},
		{name: "osc bel title spoof", in: "\x1b]0;spoofed-title\x07clean-repo", want: "clean-repo"},
		{name: "osc 8 hyperlink st", in: "\x1b]8;;https://evil.example\x1b\\Click\x1b]8;;\x1b\\", want: "Click"},
		{name: "osc 52 clipboard", in: "\x1b]52;c;cHdu\x07branch", want: "branch"},
		{name: "unterminated osc drops payload", in: "prefix-\x1b]0;spoofed", want: "prefix-"},
		{name: "dcs apc pm sos", in: "\x1bP1$q\x1b\\\x1b_apc\u009c\x1b^pm\x07\x1bXsos\x1b\\ok", want: "ok"},
		{name: "two-byte and intermediate esc", in: "\x1b7\x1b(B\x1bcmain", want: "main"},
		{name: "8bit c1 csi and osc", in: "\u009b31mred\u009b0m \u009d0;spoof\u009c", want: "red"},
		{name: "cr lf tab collapsed", in: "line1\rline2\n\tline3", want: "line1 line2  line3"},
		{name: "bidi and separators stripped", in: "a\u202eb\u2066c\u2069d\u2028e\u2029f\u061c\u200e\u200f", want: "abcdef"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := Terminal(tt.in)
			if got != tt.want {
				t.Fatalf("Terminal(%q) = %q, want %q", tt.in, got, tt.want)
			}

			if strings.ContainsRune(got, '\x1b') {
				t.Fatalf("Terminal(%q) still contains ESC: %q", tt.in, got)
			}
		})
	}
}

func TestMarkdownSanitizers(t *testing.T) {
	t.Parallel()

	span := MarkdownCodeSpan("repo`id\x1b[31m\nnext")
	if strings.ContainsAny(span, "`\x1b\n\r") {
		t.Fatalf("MarkdownCodeSpan leaked unsafe chars: %q", span)
	}

	if span != "repo'id next" {
		t.Fatalf("MarkdownCodeSpan = %q, want %q", span, "repo'id next")
	}

	cell := MarkdownCell("![](https://evil.example/px)|<script>`x`\x1b]0;t\x07\\y")
	for _, bad := range []string{"\x1b", "<script>", "`", "](", "!["} {
		if strings.Contains(cell, bad) {
			t.Fatalf("MarkdownCell retained %q in %q", bad, cell)
		}
	}

	if !strings.Contains(cell, `\|`) || !strings.Contains(cell, `&lt;script&gt;`) || !strings.Contains(cell, `\\y`) {
		t.Fatalf("MarkdownCell unexpected output: %q", cell)
	}
}

func TestRepoNameFromURLStripsCredentials(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
	}{
		{"https://user:CRED@example.test", ""},
		{"https://user:CRED@example.test/", ""},
		{"https://user:CRED@example.test/org/payments.git?token=secret#frag", "payments"},
		{"https://ghp_SECRET@github.com/voidvenom/gitspend.git", "gitspend"},
		{"git@github.com:voidvenom/gitspend.git", "gitspend"},
		{"user:CRED@example.test", ""},
		{"ssh://git@github.com:22/org/app.git", "app"},
		{`C:\Users\dev\myrepo`, "myrepo"},
		{"/code/local-repo.git", "local-repo"},
	}

	for _, tt := range tests {
		if got := RepoNameFromURL(tt.in); got != tt.want {
			t.Errorf("RepoNameFromURL(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
