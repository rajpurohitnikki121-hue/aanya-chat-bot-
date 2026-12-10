package ai

import (
	"regexp"
	"strings"
)

var (
	spaceRegex = regexp.MustCompile(`\s+`)
)

// SanitizeText cleans up output to match modern casual texting:
// - Lowercases text for that relaxed Gen Z Telegram/WhatsApp vibe
// - Trims formal trailing periods that make texts look like corporate emails
// - Normalizes whitespace without brutally slicing off words
func SanitizeText(text string) string {
	if text == "" || text == "no_output" {
		return ""
	}

	text = strings.ToLower(text)
	text = spaceRegex.ReplaceAllString(text, " ")
	text = strings.TrimSpace(text)

	// Remove dots and commas at the end of every word. Links and numbers
	// like 2.5 stay as they are.
	words := strings.Fields(text)
	out := words[:0]
	for _, w := range words {
		if !strings.Contains(w, "://") {
			w = strings.TrimRight(w, ".,")
		}
		if w != "" {
			out = append(out, w)
		}
	}

	return strings.Join(out, " ")
}
