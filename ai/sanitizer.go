package ai

import (
	"regexp"
	"strings"
)

var (
	spaceRegex      = regexp.MustCompile(`\s+`)
	replyTextRegex  = regexp.MustCompile(`"reply_text"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	looksLikeToolJS = regexp.MustCompile(`"reply_text"\s*:`)

	// profanityRegex is a safety net: even though the system prompt tells
	// the model to never use gaalis/swear words, a weaker fallback model
	// can slip up. This scrubs common Hindi/English swear words out of
	// every reply before it's ever sent, regardless of which AI provider
	// generated it.
	profanityRegex = regexp.MustCompile(`(?i)\b(madarchod|madharchod|behenchod|bahenchod|behnchod|bhosdi(?:ke|wala)?|bhosda|chutiya+|chutiye|chutia|randi|gandu|gaand(?:u)?|harami|haraami|lund|loda|lodu|bsdk|bkl|bakchod|chodu|chutad|kamine|bhadwa|chutmarike|madarjaat|fuck(?:ing|er|ed)?|mother\s*fuck\w*|shit|bitch(?:es)?|bastard|asshole|slut|whore|cunt)\b`)
)

// CleanModelText guards against a fallback AI provider echoing the
// format_response tool schema back as plain text instead of actually
// calling the tool (seen from weaker fallback models). If the raw text
// looks like that leaked JSON, it pulls just the reply_text value out
// instead of showing the user raw/malformed JSON.
func CleanModelText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return trimmed
	}
	if !looksLikeToolJS.MatchString(trimmed) {
		return raw
	}
	if m := replyTextRegex.FindStringSubmatch(trimmed); len(m) == 2 {
		unescaped := strings.ReplaceAll(m[1], `\"`, `"`)
		unescaped = strings.ReplaceAll(unescaped, `\\`, `\`)
		if unescaped != "" {
			return unescaped
		}
	}
	return ""
}

// SanitizeText cleans up output to match modern casual texting:
// - Lowercases text for that relaxed Gen Z Telegram/WhatsApp vibe
// - Trims formal trailing periods that make texts look like corporate emails
// - Normalizes whitespace without brutally slicing off words
func SanitizeText(text string) string {
	if text == "" || text == "no_output" {
		return ""
	}

	text = strings.ToLower(text)
	text = profanityRegex.ReplaceAllString(text, "")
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
