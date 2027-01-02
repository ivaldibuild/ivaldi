package comments

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var inlineCode = regexp.MustCompile("`[^`\n]*`")

// mentions reports whether a comment is addressed to @name. A quote of an
// earlier comment or a piece of code that holds the name doesn't count.
func mentions(body, name string) bool {
	fence := ""
	for line := range strings.Lines(body) {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:3]
			continue
		}
		if !strings.HasPrefix(trimmed, ">") && named(inlineCode.ReplaceAllString(line, " "), name) {
			return true
		}
	}
	return false
}

func named(text, name string) bool {
	text, tag := strings.ToLower(text), "@"+strings.ToLower(name)
	for {
		before, after, found := strings.Cut(text, tag)
		if !found {
			return false
		}
		last, _ := utf8.DecodeLastRuneInString(before)
		next, _ := utf8.DecodeRuneInString(after)
		// An account name goes on with these, and an email address leads to @.
		if (before == "" || !partOfName(last)) && (after == "" || !partOfName(next) && next != '/') {
			return true
		}
		text = after
	}
}

func partOfName(r rune) bool {
	return r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
