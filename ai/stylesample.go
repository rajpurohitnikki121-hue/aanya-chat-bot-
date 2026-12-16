package ai

import (
	"strings"
	"sync"
)

// styleSourceUsername is the Telegram @username (without the "@") whose
// texting style Ayra learns from and then reuses with everyone else.
// Change this if the reference account's username ever changes.
const styleSourceUsername = "anshariii"

const maxStyleSamples = 12

var (
	styleMu      sync.Mutex
	styleSamples []string
)

// RecordStyleSample stores a line from the style-reference account so it
// can later be used to shape Ayra's own slang/wording. Anyone else's
// messages are ignored here.
func RecordStyleSample(username, text string) {
	username = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(username)), "@")
	if username == "" || username != styleSourceUsername {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "/") {
		return
	}
	if len(text) > 200 {
		text = text[:200]
	}

	styleMu.Lock()
	defer styleMu.Unlock()
	styleSamples = append(styleSamples, text)
	if len(styleSamples) > maxStyleSamples {
		styleSamples = styleSamples[len(styleSamples)-maxStyleSamples:]
	}
}

// StyleReferenceBlock returns a system-prompt snippet built from the
// collected samples, or "" if nothing has been learned yet.
func StyleReferenceBlock() string {
	styleMu.Lock()
	samples := append([]string{}, styleSamples...)
	styleMu.Unlock()

	if len(samples) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("\n\n=== REAL STYLE REFERENCE (sikho aur sabse isi tarah bolo) ===\n")
	b.WriteString("Ek real insaan ke asli texting samples neeche hain — unke slang, shabd, aur tone ko seekho aur usi tarah ki language EVERYONE ke saath use karo (sirf isi insaan se baat karte waqt nahi):\n")
	for _, s := range samples {
		b.WriteString("- \"" + s + "\"\n")
	}
	return b.String()
}
