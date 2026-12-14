package games

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"math/rand"
	"strings"
	"sync"
	"time"

	tele "gopkg.in/telebot.v3"
)

type snakePlayer struct {
	ID    int64
	Name  string
	Pos   int
	Color color.RGBA
	Emoji string
}

type snakeGame struct {
	ChatID    int64
	HostID    int64
	Started   bool
	Over      bool
	TurnIdx   int
	LastRoll  int
	LastEvent string
	Players   []*snakePlayer
	BoardMsg  *tele.Message
	UpdatedAt time.Time
}

var (
	snakeMu    sync.Mutex
	snakeGames = make(map[int64]*snakeGame)
	snakeRng   = rand.New(rand.NewSource(time.Now().UnixNano()))

	// Snakes & Ladders matched to your 1-100 board layout
	snakeSnakes = map[int]int{
		99: 82,
		92: 73,
		86: 75,
		62: 19,
		58: 37,
		47: 26,
		16: 6,
	}
	snakeLadders = map[int]int{
		2:  23,
		7:  14,
		9:  31,
		21: 42,
		28: 84,
		51: 67,
		71: 91,
		80: 100,
	}
)

var (
	snakeJoinBtn   = tele.Btn{Unique: "snk_join", Text: "✅ Join"}
	snakeStartBtn  = tele.Btn{Unique: "snk_start", Text: "▶️ Start Game"}
	snakeLeaveBtn  = tele.Btn{Unique: "snk_leave", Text: "🚪 Leave Lobby"}
	snakeCancelBtn = tele.Btn{Unique: "snk_cancel", Text: "❌ Cancel Lobby"}
	snakeRollBtn   = tele.Btn{Unique: "snk_roll", Text: "🎲 Roll Dice"}
)

var tokenPalette = []struct {
	rgba  color.RGBA
	emoji string
}{
	{color.RGBA{225, 45, 45, 255}, "🔴"},
	{color.RGBA{35, 115, 235, 255}, "🔵"},
	{color.RGBA{35, 175, 75, 255}, "🟢"},
	{color.RGBA{240, 180, 20, 255}, "🟡"},
}

func RegisterSnake(b *tele.Bot, store *Store) {
	b.Handle("/snake", func(c tele.Context) error {
		return startSnakeLobby(c)
	})

	b.Handle(&snakeJoinBtn, func(c tele.Context) error {
		return handleSnakeJoin(c)
	})

	b.Handle(&snakeStartBtn, func(c tele.Context) error {
		return handleSnakeStart(c)
	})

	b.Handle(&snakeLeaveBtn, func(c tele.Context) error {
		return handleSnakeLeave(c)
	})

	b.Handle(&snakeCancelBtn, func(c tele.Context) error {
		return handleSnakeCancel(c)
	})

	b.Handle(&snakeRollBtn, func(c tele.Context) error {
		return handleSnakeRoll(c, store)
	})
}

func deleteOldBoardMsg(c tele.Context, oldMsg *tele.Message) {
	if c == nil || c.Bot() == nil || oldMsg == nil {
		return
	}
	_ = c.Bot().Delete(oldMsg)
}

func sendAndTrackSnakeMsg(c tele.Context, caption string, imgBytes []byte, markup *tele.ReplyMarkup) error {
	var sent *tele.Message
	var err error

	if len(imgBytes) > 0 {
		photo := &tele.Photo{
			File:    tele.FromReader(bytes.NewReader(imgBytes)),
			Caption: caption,
		}
		if markup != nil {
			sent, err = c.Bot().Send(c.Chat(), photo, markup)
		} else {
			sent, err = c.Bot().Send(c.Chat(), photo)
		}
	} else {
		if markup != nil {
			sent, err = c.Bot().Send(c.Chat(), caption, markup)
		} else {
			sent, err = c.Bot().Send(c.Chat(), caption)
		}
	}

	if err == nil && sent != nil && c.Chat() != nil {
		snakeMu.Lock()
		if g, ok := snakeGames[c.Chat().ID]; ok {
			g.BoardMsg = sent
		}
		snakeMu.Unlock()
	}
	return err
}

func startSnakeLobby(c tele.Context) error {
	if c.Sender() == nil || c.Chat() == nil {
		return nil
	}
	chatID := c.Chat().ID
	sender := c.Sender()

	snakeMu.Lock()
	var oldMsg *tele.Message
	if prev, ok := snakeGames[chatID]; ok {
		oldMsg = prev.BoardMsg
	}
	pal := tokenPalette[0]
	g := &snakeGame{
		ChatID:    chatID,
		HostID:    sender.ID,
		Started:   false,
		Over:      false,
		LastEvent: "Lobby open! Minimum 2 players needed.",
		Players: []*snakePlayer{
			{ID: sender.ID, Name: safeName(sender.FirstName, sender.Username), Pos: 1, Color: pal.rgba, Emoji: pal.emoji},
		},
		UpdatedAt: time.Now(),
	}
	snakeGames[chatID] = g
	caption := snakeCaptionText(g)
	imgBytes, _ := renderSnakeBoard(g)
	snakeMu.Unlock()

	deleteOldBoardMsg(c, oldMsg)
	return sendAndTrackSnakeMsg(c, caption, imgBytes, snakeLobbyMarkup())
}

func handleSnakeJoin(c tele.Context) error {
	if c.Sender() == nil || c.Chat() == nil {
		return nil
	}
	chatID := c.Chat().ID
	sender := c.Sender()

	snakeMu.Lock()
	g, ok := snakeGames[chatID]
	if !ok || g.Over {
		snakeMu.Unlock()
		return c.Respond(&tele.CallbackResponse{Text: "Koi active Snake lobby nahi hai, /snake se start karo"})
	}
	if g.Started {
		snakeMu.Unlock()
		return c.Respond(&tele.CallbackResponse{Text: "Game already start ho chuka hai"})
	}
	for _, p := range g.Players {
		if p.ID == sender.ID {
			snakeMu.Unlock()
			return c.Respond(&tele.CallbackResponse{Text: "Tum pehle hi join kar chuke ho"})
		}
	}
	if len(g.Players) >= len(tokenPalette) {
		snakeMu.Unlock()
		return c.Respond(&tele.CallbackResponse{Text: "Max 4 players hi join kar sakte hain"})
	}

	oldMsg := g.BoardMsg
	pal := tokenPalette[len(g.Players)]
	name := safeName(sender.FirstName, sender.Username)
	g.Players = append(g.Players, &snakePlayer{
		ID:    sender.ID,
		Name:  name,
		Pos:   1,
		Color: pal.rgba,
		Emoji: pal.emoji,
	})
	g.LastEvent = fmt.Sprintf("%s joined (%s)", name, pal.emoji)
	g.UpdatedAt = time.Now()
	caption := snakeCaptionText(g)
	imgBytes, _ := renderSnakeBoard(g)
	snakeMu.Unlock()

	_ = c.Respond(&tele.CallbackResponse{Text: "Joined " + pal.emoji})
	deleteOldBoardMsg(c, oldMsg)
	return sendAndTrackSnakeMsg(c, caption, imgBytes, snakeLobbyMarkup())
}

func handleSnakeStart(c tele.Context) error {
	if c.Sender() == nil || c.Chat() == nil {
		return nil
	}
	chatID := c.Chat().ID
	senderID := c.Sender().ID

	snakeMu.Lock()
	g, ok := snakeGames[chatID]
	if !ok || g.Over {
		snakeMu.Unlock()
		return c.Respond(&tele.CallbackResponse{Text: "Koi active lobby nahi hai"})
	}
	if g.Started {
		snakeMu.Unlock()
