package bot

import (
	"fmt"
	"html"
	"log"
	"math/rand"
	"strings"
	"sync"
	"time"
	"unicode"

	tele "gopkg.in/telebot.v3"
)

const (
	greetWait  = 5 * time.Second  // reply to a "hy" nobody answered
	deadAfter  = 3 * time.Hour    // group counts as dead after this
	maxTags    = 5
	floodCount = 6
	floodSpan  = 8 * time.Second
)

type groupState struct {
	chat    *tele.Chat
	members map[int64]string
	lastMsg time.Time
	revived bool
	active  bool // dead-chat tagging, off until an admin turns it on
	protect bool // link and flood protection, off until an admin turns it on
	greet   *time.Timer
	greetBy int64
	recent  map[int64][]time.Time
}

var (
	groupMu sync.Mutex
	groups  = map[int64]*groupState{}
	ist     = time.FixedZone("IST", 19800)
)

// written without repeated letters, see plain()
var greetings = map[string]bool{
	"hi": true, "hy": true, "hey": true, "helo": true, "hlo": true,
	"koi h": true, "koi hai": true,
}

// plain turns "Hyyy 👋!!" into "hy": letters only, repeats removed.
func plain(text string) string {
	var out []rune
	for _, r := range strings.ToLower(text) {
		if r != ' ' && !unicode.IsLetter(r) {
			continue
		}
		if len(out) > 0 && out[len(out)-1] == r {
			continue
		}
		out = append(out, r)
	}
	return strings.TrimSpace(string(out))
}

var greetReplies = []string{
	"huii hello 👀 kaise ho",
	"hy hy me hu na ✨",
	"hellooo kkrh",
	"arre koi nhi bola to me bol deti hu 😌 kaise ho",
}

var reviveLines = []string{
	"kaha gayab ho sb 👀",
	"gc itna shant kyo h yrr 😭",
	"aao aao bate kro ✨",
	"koi truth or dare khelega? /truthdare",
	"quiz khele? /quiz 👀",
}

func isGroup(chat *tele.Chat) bool {
	return chat != nil && (chat.Type == tele.ChatGroup || chat.Type == tele.ChatSuperGroup)
}

// stateOf must be called with groupMu held.
func stateOf(chat *tele.Chat) *groupState {
	g, ok := groups[chat.ID]
	if !ok {
		g = &groupState{chat: chat, members: map[int64]string{}, recent: map[int64][]time.Time{}}
		groups[chat.ID] = g
	}
	return g
}

func (kb *KavyaBot) isAdmin(chat *tele.Chat, user *tele.User) bool {
	m, err := kb.teleBot.ChatMemberOf(chat, user)
	if err != nil {
		return true // if unsure, do not delete
	}
	return m.Role == tele.Creator || m.Role == tele.Administrator
}

func hasLink(m *tele.Message) bool {
	for _, list := range []tele.Entities{m.Entities, m.CaptionEntities} {
		for _, e := range list {
			if e.Type == tele.EntityURL || e.Type == tele.EntityTextLink {
				return true
			}
		}
	}
	return false
}

// groupGuard sees every group message before the normal handlers do.
func (kb *KavyaBot) groupGuard(next tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		m := c.Message()
		if c.Callback() != nil || m == nil || m.Sender == nil || m.Sender.IsBot ||
			m.UserJoined != nil || !isGroup(m.Chat) {
			return next(c)
		}

		now := time.Now()
		uid := m.Sender.ID

		groupMu.Lock()
		g := stateOf(m.Chat)
		g.members[uid] = m.Sender.FirstName
		g.lastMsg = now
		g.revived = false

		// someone else spoke, so the greeting got company
		if g.greet != nil && g.greetBy != uid {
			g.greet.Stop()
			g.greet = nil
		}

		times := []time.Time{now}
		for _, t := range g.recent[uid] {
			if now.Sub(t) < floodSpan {
				times = append(times, t)
			}
		}
		g.recent[uid] = times
		protect := g.protect
		flood := len(times) > floodCount
		warn := len(times) == floodCount+1
		groupMu.Unlock()

		if protect && (flood || hasLink(m)) && !kb.isAdmin(m.Chat, m.Sender) {
			if err := kb.teleBot.Delete(m); err != nil {
				log.Printf("Protection delete failed (is the bot admin?): %v", err)
			}
			if !flood {
				return c.Send("link allowed nhi h yha 🙅")
			}
			if warn {
				return c.Send("itna spam nhi kro 😭")
			}
			return nil
		}

		if m.ReplyTo == nil && greetings[plain(m.Text)] {
			groupMu.Lock()
			if g.greet != nil {
				g.greet.Stop()
			}
			g.greetBy = uid
			g.greet = time.AfterFunc(greetWait, func() {
				line := greetReplies[rand.Intn(len(greetReplies))]
				if _, err := kb.teleBot.Reply(m, line); err != nil {
					log.Printf("Greeting reply failed: %v", err)
				}
			})
			groupMu.Unlock()
		}

		return next(c)
	}
}

func (kb *KavyaBot) toggle(c tele.Context, name string) error {
	if !isGroup(c.Chat()) {
		return c.Send("ye command gc me chalegi")
	}
	if !kb.isAdmin(c.Chat(), c.Sender()) {
		return c.Send("sirf admin kr skte h")
	}
	args := c.Args()
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		return c.Send(fmt.Sprintf("aise likho /%s on ya /%s off", name, name))
	}
	on := args[0] == "on"

	groupMu.Lock()
	g := stateOf(c.Chat())
	if name == "active" {
		g.active = on
	} else {
		g.protect = on
	}
	groupMu.Unlock()

	return c.Send(fmt.Sprintf("%s %s ho gya ✨", name, args[0]))
}

func (kb *KavyaBot) registerGroupFeatures() {
	kb.teleBot.Handle("/active", func(c tele.Context) error { return kb.toggle(c, "active") })
	kb.teleBot.Handle("/protect", func(c tele.Context) error { return kb.toggle(c, "protect") })
	kb.registerLogger()
	go kb.reviveLoop()
}

// reviveLoop tags a few recent chatters once when a group goes quiet.
func (kb *KavyaBot) reviveLoop() {
	for range time.Tick(10 * time.Minute) {
		if h := time.Now().In(ist).Hour(); h < 10 || h >= 22 {
			continue
		}

		type job struct {
			chat *tele.Chat
			text string
		}
		var jobs []job

		groupMu.Lock()
		for _, g := range groups {
			if !g.active || g.revived || time.Since(g.lastMsg) < deadAfter {
				continue
			}
			var tags []string
			for id, name := range g.members { // map order is random
				tags = append(tags, fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, id, html.EscapeString(name)))
				if len(tags) == maxTags {
					break
				}
			}
			g.revived = true
			jobs = append(jobs, job{g.chat, strings.Join(tags, " ") + " " + reviveLines[rand.Intn(len(reviveLines))]})
		}
		groupMu.Unlock()

		for _, j := range jobs {
			if _, err := kb.teleBot.Send(j.chat, j.text, tele.ModeHTML); err != nil {
				log.Printf("Revive message failed: %v", err)
			}
			time.Sleep(time.Second)
		}
	}
}
