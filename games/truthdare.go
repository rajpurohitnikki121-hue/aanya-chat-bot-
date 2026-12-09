package games

import (
	"fmt"
	"math/rand"

	tele "gopkg.in/telebot.v3"
)

// Truths and dares are all self-contained to the group chat — nothing that
// asks a player to contact or involve a real person outside the chat
// (an ex, a stranger, a family member), and nothing embarrassing beyond
// "harmless, fun, in-group" territory.
var truthPrompts = []string{
	"Sabse embarrassing cheez jo tumne kabhi kiya ho?",
	"Tumhari sabse badi guilty pleasure kya hai?",
	"Agar ek superpower mil jaye, kaunsi loge aur kyun?",
	"Sabse zyada kisne crush diya is group mein (bina naam liye bhi chalega)?",
	"Tumhari sabse ajeeb habit kya hai?",
	"Agar ek din ke liye kisi aur ki zindagi jee sakte, kiski jeete?",
	"Tumhara sabse bada fear kya hai?",
	"School/college ka sabse funny moment share karo.",
	"Kaunsi movie/show dekh ke sabse zyada roye ho?",
	"Agar tumhe free mein kahin bhi ghoomne jaane ko mile, kahan jaoge?",
}

var darePrompts = []string{
	"Agle 5 messages sirf emoji mein bhejo.",
	"Apna current mood ek gaane ke naam se describe karo.",
	"Group mein apni best dosti/dost ki 3 line tareef likho.",
	"Ek random fact bolo jo kisi ko pata nahi hoga.",
	"Voice note mein ek gaana ya rhyme gao (10 second).",
	"Apna last Google search (jo share kar sakte ho) yahan likho.",
	"Bina kisi punctuation ke ek paragraph likho about your day.",
	"Group ke kisi member ka naam lekar unhe ek compliment do.",
	"Apni profile photo ka ek funny caption likho.",
	"3 cheezein batao jo tumhe aaj achhi lagi.",
}

type tdSession struct {
	chatID       int64
	currentUser  int64
	currentName  string
	awaitingType bool // true once they've joined, waiting for Truth/Dare pick
}

var (
	tdSessions  = map[int64]*tdSession{} // keyed by chatID
	tdJoinBtn   = tele.Btn{Unique: "td_join", Text: "🎲 Take your turn"}
	tdTruthBtn  = tele.Btn{Unique: "td_truth", Text: "😶 Truth"}
	tdDareBtn   = tele.Btn{Unique: "td_dare", Text: "🔥 Dare"}
	tdPassOnBtn = tele.Btn{Unique: "td_join", Text: "➡️ Someone else play"}
)

func joinMarkup() *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	m.Inline(m.Row(tdJoinBtn))
	return m
}

func chooseMarkup() *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	m.Inline(m.Row(tdTruthBtn, tdDareBtn))
	return m
}

func passMarkup() *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	m.Inline(m.Row(tdPassOnBtn))
	return m
}

// RegisterTruthOrDare wires up the /truthdare command and its button flow.
func RegisterTruthOrDare(b *tele.Bot, store *Store) {
	b.Handle("/truthdare", func(c tele.Context) error {
		chatID := c.Chat().ID
		tdSessions[chatID] = &tdSession{chatID: chatID}
		return c.Send("Kaun khelega Truth or Dare? 👇", joinMarkup())
	})

	b.Handle(&tdJoinBtn, func(c tele.Context) error {
		chatID := c.Chat().ID
		sess, ok := tdSessions[chatID]
		if !ok {
			sess = &tdSession{chatID: chatID}
			tdSessions[chatID] = sess
		}
		sess.currentUser = c.Sender().ID
		sess.currentName = c.Sender().FirstName
		sess.awaitingType = true

		return c.Edit(fmt.Sprintf("%s, Truth or Dare? 👀", sess.currentName), chooseMarkup())
	})

	b.Handle(&tdTruthBtn, func(c tele.Context) error {
		return handleTruthOrDareChoice(c, store, true)
	})

	b.Handle(&tdDareBtn, func(c tele.Context) error {
		return handleTruthOrDareChoice(c, store, false)
	})
}

func handleTruthOrDareChoice(c tele.Context, store *Store, isTruth bool) error {
	chatID := c.Chat().ID
	sess, ok := tdSessions[chatID]
	if !ok || !sess.awaitingType {
		return c.Respond(&tele.CallbackResponse{Text: "Koi active round nahi hai, /truthdare se start karo"})
	}
	if c.Sender().ID != sess.currentUser {
		return c.Respond(&tele.CallbackResponse{Text: "Ye tumhari turn nahi hai 😏"})
	}

	sess.awaitingType = false

	var prompt string
	var label string
	if isTruth {
		prompt = truthPrompts[rand.Intn(len(truthPrompts))]
		label = "😶 Truth"
	} else {
		prompt = darePrompts[rand.Intn(len(darePrompts))]
		label = "🔥 Dare"
	}

	newBalance, _ := store.AddCoins(chatID, c.Sender().ID, c.Sender().FirstName, 10)

	text := fmt.Sprintf("%s — %s:\n%s\n\n+10 coins 🪙 (total: %d)", sess.currentName, label, prompt, newBalance)
	return c.Edit(text, passMarkup())
}
