package bot

import (
	"fmt"
	"html"
	"log"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	tele "gopkg.in/telebot.v3"
)

const (
	deadAfter  = 3 * time.Hour
	maxTags    = 5
	floodCount = 6
	floodSpan  = 8 * time.Second
)

type groupState struct {
	chat       *tele.Chat
	members    map[int64]string
	lastMsg    time.Time
	revived    bool
	active     bool
	protect    bool
	recent     map[int64][]time.Time
	lastTagged map[int64]time.Time // last time each member was pinged in a revive message
}

var (
	groupMu sync.Mutex
	groups  = map[int64]*groupState{}
	ist     = time.FixedZone("IST", 19800)
)

var greetings = map[string]bool{
	"hi": true, "hy": true, "hey": true, "helo": true, "hlo": true,
	"koi h": true, "koi hai": true, "wasup": true, "sup": true,
}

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
	"arre aao aao 😌 kaise ho",
}

var reviveLines = []string{
	"kaha gayab ho sb 👀",
	"gc itna shant kyo h yrr 😭",
	"aao aao bate kro ✨",
	"koi snake ya truth or dare khelega? /snake",
	"quiz khele? /quiz 👀",
	"wordle khele /new",
}

func isGroup(chat *tele.Chat) bool {
	return chat != nil && (chat.Type == tele.ChatGroup || chat.Type == tele.ChatSuperGroup)
}

func stateOf(chat *tele.Chat) *groupState {
	g, ok := groups[chat.ID]
	if !ok {
		g = &groupState{chat: chat, active: true, members: map[int64]string{}, recent: map[int64][]time.Time{}, lastTagged: map[int64]time.Time{}}
		groups[chat.ID] = g
	}
	return g
}

func (kb *KavyaBot) isAdmin(chat *tele.Chat, user *tele.User) bool {
	m, err := kb.teleBot.ChatMemberOf(chat, user)
	if err != nil {
		return true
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

func (kb *KavyaBot) groupGuard(next tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		m := c.Message()
		if c.Callback() != nil || m == nil || m.Sender == nil || m.Sender.IsBot ||
			m.UserJoined != nil || !isGroup(m.Chat) {
			return next(c)
		}

		watchGame(m)
		now := time.Now()
		uid := m.Sender.ID

		groupMu.Lock()
		g := stateOf(m.Chat)
		g.members[uid] = m.Sender.FirstName
		g.lastMsg = now
		g.revived = false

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

func (kb *KavyaBot) reviveLoop() {
	for range time.Tick(5 * time.Minute) {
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

			ids := make([]int64, 0, len(g.members))
			for id := range g.members {
				ids = append(ids, id)
			}
			// Shuffle first so members never-tagged-before (zero time) tie-break
			// randomly, then stable-sort so the least-recently-tagged members
			// come first — this rotates who gets pinged instead of always
			// hitting the same few faces every time the group goes quiet.
			rand.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
			sort.SliceStable(ids, func(i, j int) bool {
				return g.lastTagged[ids[i]].Before(g.lastTagged[ids[j]])
			})
			if len(ids) > maxTags {
				ids = ids[:maxTags]
			}

			now := time.Now()
			var tags []string
			for _, id := range ids {
				tags = append(tags, fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, id, html.EscapeString(g.members[id])))
				g.lastTagged[id] = now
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
