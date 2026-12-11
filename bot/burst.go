package bot

import (
	"strings"
	"sync"
	"time"

	tele "gopkg.in/telebot.v3"
)

type BurstCallback func(c tele.Context, aggregatedText string)

type BurstItem struct {
	Context  tele.Context
	Messages []string
	Timer    *time.Timer
}

// burstKey keeps each person's messages separate, so the reply tags the right one.
type burstKey struct {
	chatID int64
	userID int64
}

type BurstManager struct {
	mu         sync.Mutex
	delay      time.Duration
	pending    map[burstKey]*BurstItem
	onComplete BurstCallback
}

func NewBurstManager(delaySec float64, onComplete BurstCallback) *BurstManager {
	return &BurstManager{
		delay:      time.Duration(delaySec * float64(time.Second)),
		pending:    make(map[burstKey]*BurstItem),
		onComplete: onComplete,
	}
}

func (b *BurstManager) AddMessage(c tele.Context, text string) {
	if isGameGuess(c.Message()) {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	key := burstKey{chatID: c.Chat().ID, userID: c.Sender().ID}
	item, exists := b.pending[key]

	if !exists {
		item = &BurstItem{
			Context:  c,
			Messages: []string{text},
		}
		item.Timer = time.AfterFunc(b.delay, func() {
			b.flush(key)
		})
		b.pending[key] = item
	} else {
		item.Timer.Stop()
		item.Messages = append(item.Messages, text)
		item.Context = c // Update context to the latest message
		item.Timer = time.AfterFunc(b.delay, func() {
			b.flush(key)
		})
	}
}

func (b *BurstManager) flush(key burstKey) {
	b.mu.Lock()
	item, exists := b.pending[key]
	if !exists {
		b.mu.Unlock()
		return
	}
	delete(b.pending, key)
	b.mu.Unlock()

	combined := strings.Join(item.Messages, "\n")
	b.onComplete(item.Context, combined)
}
