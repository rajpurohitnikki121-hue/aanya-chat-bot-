package bot

import (
	"fmt"
	"html"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"

	tele "gopkg.in/telebot.v3"
)

// startedUsers stops the same user being logged again and again (until restart).
var startedUsers sync.Map

// sendLog posts to the logger group set in LOG_CHAT_ID.
func (kb *KavyaBot) sendLog(text string) {
	id, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("LOG_CHAT_ID")), 10, 64)
	if err != nil {
		return // logger not set
	}
	if _, err := kb.teleBot.Send(tele.ChatID(id), text, tele.ModeHTML); err != nil {
		log.Printf("Logger message failed (is the bot in the logger group?): %v", err)
	}
}

func userTag(u *tele.User) string {
	if u == nil {
		return "unknown"
	}
	tag := fmt.Sprintf(`<a href="tg://user?id=%d">%s</a> [<code>%d</code>]`, u.ID, html.EscapeString(u.FirstName), u.ID)
	if u.Username != "" {
		tag += " @" + u.Username
	}
	return tag
}

func (kb *KavyaBot) logStart(c tele.Context) {
	u := c.Sender()
	if u == nil || c.Chat().Type != tele.ChatPrivate {
		return
	}
	if _, seen := startedUsers.LoadOrStore(u.ID, true); !seen {
		kb.sendLog("👤 user ne bot start kiya\n" + userTag(u))
	}
}

func inChat(m *tele.ChatMember) bool {
	return m != nil && m.Role != tele.Left && m.Role != tele.Kicked
}

func (kb *KavyaBot) registerLogger() {
	// use this in the logger group to find its id
	kb.teleBot.Handle("/chatid", func(c tele.Context) error {
		return c.Send(fmt.Sprintf("%d", c.Chat().ID))
	})

	// fires when the bot itself is added to or removed from a group
	kb.teleBot.Handle(tele.OnMyChatMember, func(c tele.Context) error {
		up := c.ChatMember()
		if up == nil || !isGroup(up.Chat) {
			return nil
		}
		was, is := inChat(up.OldChatMember), inChat(up.NewChatMember)
		if was == is {
			return nil // only a permission change
		}

		title := fmt.Sprintf("%s [<code>%d</code>]", html.EscapeString(up.Chat.Title), up.Chat.ID)
		if is {
			kb.sendLog("✅ bot gc me add hua\n" + title + "\nkisne: " + userTag(up.Sender))
		} else {
			groupMu.Lock()
			delete(groups, up.Chat.ID)
			groupMu.Unlock()
			forgetChat(up.Chat.ID)
			kb.sendLog("❌ bot gc se remove hua\n" + title + "\nkisne: " + userTag(up.Sender))
		}
		return nil
	})
}
