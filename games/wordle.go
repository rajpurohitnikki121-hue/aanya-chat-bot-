package games

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	tele "gopkg.in/telebot.v3"
)

// ===== session state =====

type wordleSession struct {
	mu          sync.Mutex
	chatID      int64
	answer      string
	wordLength  int
	guesses     []string // each already uppercased
	starterID   int64
	starterName string
	boardMsg    *tele.Message
	lastActive  time.Time
	timer       *time.Timer
	ended       bool
	bot         *tele.Bot
	store       *Store
}

var (
	sessMu   sync.Mutex
	sessions = map[int64]*wordleSession{} // keyed by chatID
)

const (
	maxWordleGuesses  = 30
	wordleIdleTimeout = 10 * time.Minute
)

var wordleCellBtn = tele.Btn{Unique: "wordle_cell", Text: ""}

// RegisterWordle wires up /new(+4/5/6), /end, /wordlescore, /wordleboard.
//
// NOTE on command naming: the bot already has a simple coins leaderboard at
// /leaderboard (see bot/bot.go). telebot only keeps the LAST handler
// registered for a given command string, so Wordle's richer leaderboard/
// score commands are registered under their own names (/wordleboard,
// /wordlescore) instead of overwriting /leaderboard.
func RegisterWordle(b *tele.Bot, store *Store) {
	EnsureWordLists([]int{4, 5, 6})

	b.Handle("/new", func(c tele.Context) error { return startWordleCommand(c, b, store, 5) })
	b.Handle("/new4", func(c tele.Context) error { return startWordleCommand(c, b, store, 4) })
	b.Handle("/new5", func(c tele.Context) error { return startWordleCommand(c, b, store, 5) })
	b.Handle("/new6", func(c tele.Context) error { return startWordleCommand(c, b, store, 6) })
	b.Handle("/end", func(c tele.Context) error { return endWordleCommand(c, b) })
	b.Handle("/wordleboard", func(c tele.Context) error { return wordleLeaderboardCommand(c, store) })
	b.Handle("/wordlescore", func(c tele.Context) error { return wordleScoreCommand(c, store) })

	b.Handle(&wordleCellBtn, func(c tele.Context) error {
		return c.Respond(&tele.CallbackResponse{
			Text:      "🟩 sahi letter sahi jagah  🟦 word me h par jagah galat  🟥 word me nahi h",
			ShowAlert: true,
		})
	})
}

// TryHandleWordleGuess is called from the bot's main OnText handler, before
// anything else, for every plain-text group/DM message. It returns true if
// the message was consumed as a Wordle guess (so the caller should stop
// processing it any further), false otherwise.
func TryHandleWordleGuess(c tele.Context) bool {
	msg := c.Message()
	if msg == nil || msg.Text == "" || strings.HasPrefix(msg.Text, "/") {
		return false
	}

	sessMu.Lock()
	sess, ok := sessions[c.Chat().ID]
	sessMu.Unlock()
	if !ok {
		return false
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.ended {
		return false
	}

	guess := strings.ToUpper(strings.TrimSpace(msg.Text))
	if len(guess) != sess.wordLength {
		return false // not even guess-shaped for this game; let other handlers see it
	}
	for _, r := range guess {
		if r < 'A' || r > 'Z' {
			return false
		}
	}

	for _, g := range sess.guesses {
		if g == guess {
			sendAndAutoDelete(c, "ye word pehle hi try kar chuke ho 👀")
			return true
		}
	}

	if !IsValidGuess(guess, sess.wordLength) {
		sendAndAutoDelete(c, "ye valid English word nahi lagta 🤔")
		return true
	}

	sess.guesses = append(sess.guesses, guess)
	sess.lastActive = time.Now()
	playerName, _ := playerIdentity(c)

	if guess == sess.answer || len(sess.guesses) >= maxWordleGuesses {
		finishWordle(c, sess, guess == sess.answer, playerName)
		return true
	}

	renderWordleBoard(c, sess, playerName)
	return true
}

// playerIdentity returns a display name and a stable ID for coin/score
// tracking, handling anonymous-admin messages (sent via the group's own
// identity rather than a real user) the same way a real user is handled.
func playerIdentity(c tele.Context) (name string, id int64) {
	if sc := c.Message().SenderChat; sc != nil {
		if sc.Title != "" {
			return sc.Title, sc.ID
		}
	}
	u := c.Sender()
	if u.FirstName != "" {
		return u.FirstName, u.ID
	}
	if u.Username != "" {
		return u.Username, u.ID
	}
	return "player", u.ID
}

func startWordleCommand(c tele.Context, b *tele.Bot, store *Store, wordLength int) error {
	chatID := c.Chat().ID

	sessMu.Lock()
	if existing, ok := sessions[chatID]; ok && !existing.ended {
		sessMu.Unlock()
		return c.Send("ek game pehle se chal raha h isi chat me, pehle /end karo ya khatam hone do")
	}
	sessMu.Unlock()

	starterName, starterID := playerIdentity(c)
	answer := RandomAnswer(wordLength)

	sess := &wordleSession{
		chatID:      chatID,
		answer:      answer,
		wordLength:  wordLength,
		starterID:   starterID,
		starterName: starterName,
		lastActive:  time.Now(),
		bot:         b,
		store:       store,
	}

	sessMu.Lock()
	sessions[chatID] = sess
	sessMu.Unlock()

	text, markup := wordleBoardView(sess, "", true)
	msg, err := sendBoardMessage(b, c.Chat(), text, markup)
	if err != nil {
		sessMu.Lock()
		delete(sessions, chatID)
		sessMu.Unlock()
		return fmt.Errorf("send wordle board: %w", err)
	}

	sess.mu.Lock()
	sess.boardMsg = msg
	sess.mu.Unlock()
	scheduleAutoEnd(sess)
	return nil
}

func scheduleAutoEnd(sess *wordleSession) {
	sess.mu.Lock()
	if sess.timer != nil {
		sess.timer.Stop()
	}
	sess.timer = time.AfterFunc(wordleIdleTimeout, func() {
		sess.mu.Lock()
		if sess.ended {
			sess.mu.Unlock()
			return
		}
		sess.ended = true
		chat := &tele.Chat{ID: sess.chatID}
		answer := sess.answer
		sess.mu.Unlock()

		sessMu.Lock()
		delete(sessions, sess.chatID)
		sessMu.Unlock()

		if _, err := sess.bot.Send(chat, fmt.Sprintf("10 min se koi guess nahi aaya, game khatam ⏳\nword tha: %s", answer)); err != nil {
			log.Printf("wordle auto-end notify failed: %v", err)
		}
	})
	sess.mu.Unlock()
}

func canEndWordle(c tele.Context, sess *wordleSession) bool {
	if c.Chat().Type == tele.ChatPrivate {
		return true
	}
	_, uid := playerIdentity(c)
	if uid == sess.starterID {
		return true
	}
	member, err := c.Bot().ChatMemberOf(c.Chat(), c.Sender())
	if err != nil {
		return false
	}
	return member.Role == tele.Creator || member.Role == tele.Administrator
}

func endWordleCommand(c tele.Context, b *tele.Bot) error {
	chatID := c.Chat().ID
	sessMu.Lock()
	sess, ok := sessions[chatID]
	sessMu.Unlock()
	if !ok {
		return c.Send("is chat me koi Wordle game chal hi nahi raha")
	}

	sess.mu.Lock()
	if sess.ended {
		sess.mu.Unlock()
		return nil
	}
	if !canEndWordle(c, sess) {
		sess.mu.Unlock()
		return c.Send("sirf jisne start kiya tha ya group admin hi /end kar sakte hain")
	}
	sess.ended = true
	if sess.timer != nil {
		sess.timer.Stop()
	}
	answer := sess.answer
	sess.mu.Unlock()

	sessMu.Lock()
	delete(sessions, chatID)
	sessMu.Unlock()

	return c.Send(fmt.Sprintf("game end kar diya, word tha: %s", answer))
}

// finishWordle closes out a session exactly once — guarded by the session's
// own mutex, which the caller (TryHandleWordleGuess) already holds — so a
// race between a winning guess and the idle timer can't double-fire.
func finishWordle(c tele.Context, sess *wordleSession, won bool, playerName string) {
	sess.ended = true
	if sess.timer != nil {
		sess.timer.Stop()
	}

	sessMu.Lock()
	delete(sessions, sess.chatID)
	sessMu.Unlock()

	text, markup := wordleBoardView(sess, playerName, false)
	if sess.boardMsg != nil {
		if err := editBoardMessage(sess.bot, sess.boardMsg, text, markup); err != nil {
			log.Printf("wordle finish edit failed: %v", err)
		}
	}

	if !won {
		_, _ = sess.bot.Send(c.Chat(), fmt.Sprintf("guesses khatam ho gaye 😭 word tha: %s", sess.answer))
		return
	}

	points := (31 - len(sess.guesses)) + (sess.wordLength-4)*5
	_, uid := playerIdentity(c)
	_, _ = sess.bot.Send(c.Chat(), fmt.Sprintf("🎉 %s ne sahi guess kiya! +%d points (%d guesses me)", playerName, points, len(sess.guesses)))

	if sess.store != nil {
		if err := sess.store.RecordWordleWin(sess.chatID, uid, playerName, points, sess.wordLength, len(sess.guesses), time.Now()); err != nil {
			log.Printf("wordle win record failed: %v", err)
		}
		if _, err := sess.store.AddCoins(sess.chatID, uid, playerName, points); err != nil {
			log.Printf("wordle coin award failed: %v", err)
		}
	}
}

func renderWordleBoard(c tele.Context, sess *wordleSession, playerName string) {
	text, markup := wordleBoardView(sess, playerName, true)
	if sess.boardMsg != nil {
		if err := editBoardMessage(sess.bot, sess.boardMsg, text, markup); err != nil {
			log.Printf("wordle board edit failed: %v", err)
		}
	}
}

// sendBoardMessage and editBoardMessage only pass a *tele.ReplyMarkup option
// through when it's actually non-nil. A nil *tele.ReplyMarkup boxed into the
// variadic interface{} telebot takes is NOT the same as "no option given" —
// telebot would see a non-nil interface wrapping a nil pointer and try to
// read its fields, which panics. So when there's no markup yet (zero
// guesses), we simply don't pass the option at all.
func sendBoardMessage(b *tele.Bot, chat *tele.Chat, text string, markup *tele.ReplyMarkup) (*tele.Message, error) {
	if markup == nil {
		return b.Send(chat, text)
	}
	return b.Send(chat, text, markup)
}

func editBoardMessage(b *tele.Bot, msg *tele.Message, text string, markup *tele.ReplyMarkup) error {
	var err error
	if markup == nil {
		_, err = b.Edit(msg, text)
	} else {
		_, err = b.Edit(msg, text, markup)
	}
	return err
}

// wordleBoardView builds the board message text and inline keyboard.
// inProgress controls whether we still show "guess" wording vs a finished
// game's framing.
func wordleBoardView(sess *wordleSession, lastPlayer string, inProgress bool) (string, *tele.ReplyMarkup) {
	var b strings.Builder
	fmt.Fprintf(&b, "🔤 Wordle (%d letters)\n", sess.wordLength)
	fmt.Fprintf(&b, "Guesses: %d/%d\n", len(sess.guesses), maxWordleGuesses)
	b.WriteString("🟩 sahi jagah  🟦 word me h galat jagah  🟥 word me nahi h\n")
	if lastPlayer != "" {
		fmt.Fprintf(&b, "\nLast guess by %s: %s", lastPlayer, lastGuessDisplay(sess))
	}
	if !inProgress {
		if lastPlayerWon(sess) {
			b.WriteString("\n\n✅ solved!")
		}
	}

	markup := wordleBoardMarkup(sess)
	return b.String(), markup
}

func lastGuessDisplay(sess *wordleSession) string {
	if len(sess.guesses) == 0 {
		return ""
	}
	last := sess.guesses[len(sess.guesses)-1]
	colors := wordleColor(last, sess.answer)
	var out strings.Builder
	for i, r := range last {
		out.WriteString(emojiFor(colors[i]))
		out.WriteRune(r)
	}
	return out.String()
}

func lastPlayerWon(sess *wordleSession) bool {
	if len(sess.guesses) == 0 {
		return false
	}
	return sess.guesses[len(sess.guesses)-1] == sess.answer
}

// wordleBoardMarkup renders one inline button per letter, capped so the
// total stays under Telegram's 100-button limit: only the most recent
// 100/wordLength guess-rows are shown.
func wordleBoardMarkup(sess *wordleSession) *tele.ReplyMarkup {
	if len(sess.guesses) == 0 {
		return nil
	}

	maxRows := 100 / sess.wordLength
	guesses := sess.guesses
	if len(guesses) > maxRows {
		guesses = guesses[len(guesses)-maxRows:]
	}

	m := &tele.ReplyMarkup{}
	var rows []tele.Row
	for _, g := range guesses {
		colors := wordleColor(g, sess.answer)
		var btns []tele.Btn
		for i, r := range g {
			btn := wordleCellBtn
			btn.Text = emojiFor(colors[i]) + string(r)
			btns = append(btns, btn)
		}
		rows = append(rows, m.Row(btns...))
	}
	m.Inline(rows...)
	return m
}

func emojiFor(color string) string {
	switch color {
	case "green":
		return "🟩"
	case "yellow":
		return "🟦"
	default:
		return "🟥"
	}
}

// wordleColor implements standard two-pass Wordle coloring: greens first
// (consuming their answer-letter slot), then yellows only from whatever
// answer-letter slots are still unused, so repeated letters are handled
// correctly (e.g. guessing "ERROR" against answer "ROBOT" doesn't over-credit
// the repeated R).
func wordleColor(guess, answer string) []string {
	n := len(guess)
	colors := make([]string, n)
	used := make([]bool, n)

	ag := []rune(guess)
	aa := []rune(answer)

	for i := 0; i < n; i++ {
		if ag[i] == aa[i] {
			colors[i] = "green"
			used[i] = true
		}
	}
	for i := 0; i < n; i++ {
		if colors[i] == "green" {
			continue
		}
		found := false
		for j := 0; j < n; j++ {
			if used[j] || aa[j] != ag[i] {
				continue
			}
			used[j] = true
			found = true
			break
		}
		if found {
			colors[i] = "yellow"
		} else {
			colors[i] = "gray"
		}
	}
	return colors
}

// sendAndAutoDelete sends a short warning and removes it a few seconds
// later, so "already guessed"/"invalid word" noise doesn't clutter the chat.
func sendAndAutoDelete(c tele.Context, text string) {
	msg, err := c.Bot().Send(c.Chat(), text)
	if err != nil {
		return
	}
	time.AfterFunc(5*time.Second, func() {
		_ = c.Bot().Delete(msg)
	})
}

// ===== leaderboard / score commands =====

func loadISTLocation() *time.Location {
	if loc, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return loc
	}
	return time.FixedZone("IST", 5*3600+1800)
}

// sinceUnixForPeriod returns the unix timestamp a period starts at, in IST,
// or 0 for "all time". Week starts Monday.
func sinceUnixForPeriod(period string) int64 {
	loc := loadISTLocation()
	now := time.Now().In(loc)

	switch period {
	case "today":
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		return start.Unix()
	case "week":
		weekday := int(now.Weekday())
		if weekday == 0 {
			weekday = 7 // Sunday -> 7, so Monday is day 1
		}
		daysSinceMonday := weekday - 1
		monday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -daysSinceMonday)
		return monday.Unix()
	case "month":
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
		return start.Unix()
	case "year":
		start := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, loc)
		return start.Unix()
	default: // "all"
		return 0
	}
}

type leaderboardArgs struct {
	scope      string // "group" | "global"
	period     string // "today" | "week" | "month" | "year" | "all"
	wordLength int    // 0 = any
}

func parseLeaderboardArgs(args []string) leaderboardArgs {
	out := leaderboardArgs{scope: "group", period: "all", wordLength: 0}
	for _, a := range args {
		a = strings.ToLower(strings.TrimSpace(a))
		switch a {
		case "group", "global":
			out.scope = a
		case "today", "week", "month", "year", "all":
			out.period = a
		case "4", "5", "6":
			n, _ := strconv.Atoi(a)
			out.wordLength = n
		}
	}
	return out
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func scopeAndLengthLabels(a leaderboardArgs) (scopeLabel, lengthLabel string) {
	scopeLabel = capitalize(a.scope)
	lengthLabel = "any length"
	if a.wordLength != 0 {
		lengthLabel = fmt.Sprintf("%d-letter", a.wordLength)
	}
	return
}

func wordleLeaderboardCommand(c tele.Context, store *Store) error {
	args := parseLeaderboardArgs(c.Args())
	chatID := c.Chat().ID
	if args.scope == "global" {
		chatID = 0
	}
	since := sinceUnixForPeriod(args.period)

	entries, err := store.WordleLeaderboard(chatID, since, args.wordLength, 10)
	if err != nil {
		return c.Send("leaderboard abhi load nahi ho paya, thodi der baad try karo")
	}
	if len(entries) == 0 {
		return c.Send("abhi tak koi Wordle win nahi hua, /new se shuru karo")
	}

	scopeLabel, lengthLabel := scopeAndLengthLabels(args)
	var b strings.Builder
	fmt.Fprintf(&b, "🏆 Wordle Leaderboard — %s, %s, %s\n", scopeLabel, capitalize(args.period), lengthLabel)
	for i, e := range entries {
		fmt.Fprintf(&b, "%d. %s — %d pts (%d wins)\n", i+1, e.FirstName, e.Points, e.Wins)
	}
	return c.Send(b.String())
}

func wordleScoreCommand(c tele.Context, store *Store) error {
	args := parseLeaderboardArgs(c.Args())
	chatID := c.Chat().ID
	if args.scope == "global" {
		chatID = 0
	}
	since := sinceUnixForPeriod(args.period)

	targetName, targetID := c.Sender().FirstName, c.Sender().ID
	if reply := c.Message().ReplyTo; reply != nil && reply.Sender != nil {
		targetName, targetID = reply.Sender.FirstName, reply.Sender.ID
	}
	if targetName == "" {
		targetName = "is user"
	}

	score, err := store.WordleScoreFor(chatID, targetID, since, args.wordLength)
	if err != nil {
		return c.Send("score abhi load nahi ho paya, thodi der baad try karo")
	}

	scopeLabel, lengthLabel := scopeAndLengthLabels(args)
	if score.Wins == 0 {
		return c.Send(fmt.Sprintf("%s ka abhi tak koi Wordle win nahi hai (%s, %s, %s)", targetName, scopeLabel, capitalize(args.period), lengthLabel))
	}
	return c.Send(fmt.Sprintf("📊 %s — %s, %s, %s\nPoints: %d\nWins: %d\nRank: #%d",
		targetName, scopeLabel, capitalize(args.period), lengthLabel, score.Points, score.Wins, score.Rank))
}
