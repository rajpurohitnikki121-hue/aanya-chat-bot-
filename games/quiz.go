package games

import (
	"fmt"
	"math/rand"

	tele "gopkg.in/telebot.v3"
)

type quizQuestion struct {
	question string
	options  []string
	correct  int // index into options
}

var quizBank = []quizQuestion{
	{"Bharat ki rajdhani kya hai?", []string{"Mumbai", "Delhi", "Kolkata", "Chennai"}, 1},
	{"Sabse bada planet kaunsa hai?", []string{"Earth", "Mars", "Jupiter", "Saturn"}, 2},
	{"Taj Mahal kis shehar mein hai?", []string{"Agra", "Jaipur", "Lucknow", "Varanasi"}, 0},
	{"1 dozen mein kitne hote hain?", []string{"10", "12", "14", "16"}, 1},
	{"Cricket mein ek over mein kitni balls hoti hain?", []string{"4", "5", "6", "8"}, 2},
	{"Sabse lambi nadi kaunsi hai (world)?", []string{"Ganga", "Amazon", "Nile", "Yangtze"}, 2},
	{"Human body mein sabse bada organ kaunsa hai?", []string{"Liver", "Heart", "Skin", "Brain"}, 2},
	{"'RAM' ka full form kya hai (computers)?", []string{"Random Access Memory", "Real Active Memory", "Run Access Mode", "Rapid Action Memory"}, 0},
	{"Independence Day India mein kab manaya jaata hai?", []string{"26 Jan", "15 Aug", "2 Oct", "1 May"}, 1},
	{"Sabse chhota prime number kaunsa hai?", []string{"0", "1", "2", "3"}, 2},
}

type quizSession struct {
	question quizQuestion
}

var quizSessions = map[int64]*quizSession{} // keyed by chatID

var quizOptBtns = []tele.Btn{
	{Unique: "quiz_opt0", Text: ""},
	{Unique: "quiz_opt1", Text: ""},
	{Unique: "quiz_opt2", Text: ""},
	{Unique: "quiz_opt3", Text: ""},
}

// RegisterQuiz wires up the /quiz command and its answer buttons.
func RegisterQuiz(b *tele.Bot, store *Store) {
	b.Handle("/quiz", func(c tele.Context) error {
		chatID := c.Chat().ID
		q := quizBank[rand.Intn(len(quizBank))]
		quizSessions[chatID] = &quizSession{question: q}

		m := &tele.ReplyMarkup{}
		var rows []tele.Row
		for i, opt := range q.options {
			btn := quizOptBtns[i]
			btn.Text = opt
			rows = append(rows, m.Row(btn))
		}
		m.Inline(rows...)

		return c.Send("🧠 Quiz Time!\n"+q.question, m)
	})

	for i := range quizOptBtns {
		idx := i // capture for closure
		b.Handle(&quizOptBtns[idx], func(c tele.Context) error {
			return handleQuizAnswer(c, store, idx)
		})
	}
}

func handleQuizAnswer(c tele.Context, store *Store, chosen int) error {
	chatID := c.Chat().ID
	sess, ok := quizSessions[chatID]
	if !ok {
		return c.Respond(&tele.CallbackResponse{Text: "Koi active quiz nahi hai, /quiz se start karo"})
	}

	correctOpt := sess.question.options[sess.question.correct]
	delete(quizSessions, chatID) // one answer closes the round

	if chosen == sess.question.correct {
		newBalance, _ := store.AddCoins(chatID, c.Sender().ID, c.Sender().FirstName, 15)
		text := fmt.Sprintf("✅ %s got it right! Answer: %s\n+15 coins 🪙 (total: %d)", c.Sender().FirstName, correctOpt, newBalance)
		return c.Edit(text)
	}

	text := fmt.Sprintf("❌ %s, galat jawab. Sahi tha: %s", c.Sender().FirstName, correctOpt)
	return c.Edit(text)
}
