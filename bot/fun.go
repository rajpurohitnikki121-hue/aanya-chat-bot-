package bot

import (
	"fmt"
	"html"
	"log"
	"math/rand"
	"strings"
	"sync"
	"time"

	tele "gopkg.in/telebot.v3"
)

var coupleNotes = []string{
	"tum saath ho to chai bhi mithi lgti h ☕",
	"ladai roz hogi par block koi nhi krega 😌",
	"ek rutha to dusra momos leke aayega 🥟",
	"do pagal or ek hi charger 🔌",
	"nazar na lage is jodi ko 🧿",
	"msg ka reply late aaya to khair nhi 👀",
	"dosti ho ya pyar masti full h ✨",
	"aaj ki sbse cute jodi yhi h 🦋",
	"ek bole kkrh dusra bole tujhe yaad 😭",
	"gc walo party to bnti h 🎉",
	"dono ki wifi aaj connect ho gyi 📶",
	"ek khana bnaye dusra bs khaye 🍛",
}

type couple struct {
	day  string
	text string
}

type afkInfo struct {
	name   string
	reason string
	since  time.Time
	until  time.Time // zero if no time was given
}

var (
	funMu   sync.Mutex
	couples = map[int64]couple{}
	afkByID = map[int64]*afkInfo{}
	afkName = map[string]int64{} // lowercase username -> user ID
)

func mention(id int64, name string) string {
	return fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, id, html.EscapeString(name))
}

func howLong(d time.Duration) string {
	m := int(d.Minutes())
	switch {
	case m < 1:
		return "abhi abhi"
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m < 1440:
		return fmt.Sprintf("%d ghante %d min", m/60, m%60)
	}
	return fmt.Sprintf("%d din %d ghante", m/1440, m%1440/60)
}

func (a *afkInfo) details() string {
	text := fmt.Sprintf("reason: %s\nkabse: %s (%s se)",
		html.EscapeString(a.reason), a.since.In(ist).Format("02 Jan 03:04 PM"), howLong(time.Since(a.since)))
	if !a.until.IsZero() {
		text += "\nkab tak: " + a.until.In(ist).Format("02 Jan 03:04 PM")
	}
	return text
}

func isAfkCommand(text string) bool {
	f := strings.Fields(strings.ToLower(text))
	return len(f) > 0 && (f[0] == "/afk" || strings.HasPrefix(f[0], "/afk@"))
}

func (kb *KavyaBot) say(m *tele.Message, text string) {
	if _, err := kb.teleBot.Reply(m, text, tele.ModeHTML); err != nil {
		log.Printf("Reply failed: %v", err)
	}
}

// afkGuard welcomes back people who were off and tells others when someone is off.
func (kb *KavyaBot) afkGuard(next tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		m := c.Message()
		if c.Callback() != nil || m == nil || m.Sender == nil || m.Sender.IsBot || m.UserJoined != nil {
			return next(c)
		}

		var out []string
		funMu.Lock()
		if a, ok := afkByID[m.Sender.ID]; ok && !isAfkCommand(m.Text) {
			delete(afkByID, m.Sender.ID)
			delete(afkName, strings.ToLower(m.Sender.Username))
			out = append(out, fmt.Sprintf("%s wapas aagye ✨ %s off the", mention(m.Sender.ID, a.name), howLong(time.Since(a.since))))
		}

		// who is this message replying to or tagging?
		ids := map[int64]bool{}
		if m.ReplyTo != nil && m.ReplyTo.Sender != nil {
			ids[m.ReplyTo.Sender.ID] = true
		}
		for _, e := range m.Entities {
			if e.Type == tele.EntityTMention && e.User != nil {
				ids[e.User.ID] = true
			}
		}
		for _, w := range strings.Fields(strings.ToLower(m.Text)) {
			if strings.HasPrefix(w, "@") {
				if id, ok := afkName[strings.Trim(w, "@!?:")]; ok {
					ids[id] = true
				}
			}
		}
		for id := range ids {
			if a, ok := afkByID[id]; ok && id != m.Sender.ID {
				out = append(out, mention(id, a.name)+" is off\n"+a.details())
			}
		}
		funMu.Unlock()

		for _, text := range out {
			kb.say(m, text)
		}
		return next(c)
	}
}

func (kb *KavyaBot) registerFun() {
	// /afk reason   or   /afk 30m reason   (also 2h, 1h30m)
	kb.teleBot.Handle("/afk", func(c tele.Context) error {
		u := c.Sender()
		args := c.Args()
		a := &afkInfo{name: u.FirstName, since: time.Now()}
		if len(args) > 0 {
			if d, err := time.ParseDuration(args[0]); err == nil && d > 0 {
				a.until = a.since.Add(d)
				args = args[1:]
			}
		}
		a.reason = strings.Join(args, " ")
		if r := []rune(a.reason); len(r) > 100 {
			a.reason = string(r[:100])
		}
		if a.reason == "" {
			a.reason = "btaya nhi"
		}

		funMu.Lock()
		afkByID[u.ID] = a
		if u.Username != "" {
			afkName[strings.ToLower(u.Username)] = u.ID
		}
		text := mention(u.ID, a.name) + " ab off h 😴\n" + a.details()
		funMu.Unlock()

		return c.Reply(text, tele.ModeHTML)
	})

	// one couple per group per day, picked from people who have been chatting
	kb.teleBot.Handle("/couple", func(c tele.Context) error {
		chat := c.Chat()
		if !isGroup(chat) {
			return c.Send("ye command gc me chalegi")
		}
		today := time.Now().In(ist).Format("2006-01-02")

		funMu.Lock()
		defer funMu.Unlock()
		if old, ok := couples[chat.ID]; ok && old.day == today {
			return c.Reply("aaj ki jodi chun li gyi h 👀\n\n"+old.text, tele.ModeHTML)
		}

		var people []string
		groupMu.Lock()
		for id, name := range stateOf(chat).members {
			people = append(people, mention(id, name))
		}
		groupMu.Unlock()

		if len(people) < 2 {
			return c.Reply("pehle 2 log to bat kro gc me 😭")
		}
		rand.Shuffle(len(people), func(i, j int) { people[i], people[j] = people[j], people[i] })

		text := fmt.Sprintf("💞 aaj ki jodi\n\n%s ❤️ %s\n\n<i>%s</i>",
			people[0], people[1], coupleNotes[rand.Intn(len(coupleNotes))])
		couples[chat.ID] = couple{day: today, text: text}
		return c.Send(text, tele.ModeHTML)
	})
}
