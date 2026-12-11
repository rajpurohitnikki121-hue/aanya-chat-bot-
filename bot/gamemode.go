package bot

import (
	"regexp"
	"sync"
	"time"

	tele "gopkg.in/telebot.v3"
)

// While a word game is running, guesses must not get an AI reply.
var (
	gameMu    sync.Mutex
	gameUntil = map[int64]time.Time{}

	gameStartRe = regexp.MustCompile(`(?i)^/(new[456]?|wordle)(@\w+)?(\s|$)`)
	gameEndRe   = regexp.MustCompile(`(?i)^/end(@\w+)?(\s|$)`)
	guessRe     = regexp.MustCompile(`^\s*[A-Za-z]{4,6}\s*$`)
)

func watchGame(m *tele.Message) {
	gameMu.Lock()
	defer gameMu.Unlock()
	switch {
	case gameStartRe.MatchString(m.Text):
		gameUntil[m.Chat.ID] = time.Now().Add(15 * time.Minute)
	case gameEndRe.MatchString(m.Text):
		delete(gameUntil, m.Chat.ID)
	}
}

func isGameGuess(m *tele.Message) bool {
	if m == nil || !isGroup(m.Chat) || !guessRe.MatchString(m.Text) {
		return false
	}
	gameMu.Lock()
	defer gameMu.Unlock()
	if time.Now().After(gameUntil[m.Chat.ID]) {
		return false
	}
	gameUntil[m.Chat.ID] = time.Now().Add(15 * time.Minute)
	return true
}
