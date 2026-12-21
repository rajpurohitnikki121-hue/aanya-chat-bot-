package games

import (
	"fmt"
	"html"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	tele "gopkg.in/telebot.v3"
)

type wordleSession struct {
	mu         sync.Mutex
	chatID     int64
	answer     string
	wordLength int
	guesses    []string // each already uppercased
	starterID  int64
	timer      *time.Timer
	ended      bool
	bot        *tele.Bot
	store      *Store
}

var (
	sessMu   sync.Mutex
	sessions = map[int64]*wordleSession{} // keyed by chatID
)

const (
	maxWordleGuesses  = 30
	wordleIdleTimeout = 10 * time.Minute
)

var wordleBoardBtn = tele.Btn{Unique: "wlb"}

// RegisterWordle wires up /new(2-6), /end, /wordlescore, /wordleboard.
func RegisterWordle(b *tele.Bot, store *Store) {
	EnsureWordLists([]int{2, 3, 4, 5, 6})

	start := func(command string, length int) {
		b.Handle(command, func(c tele.Context) error { return startWordleCommand(c, b, store, length) })
	}
	start("/new", 5)
	for n := 2; n <= 6; n++ {
		start("/new"+strconv.Itoa(n), n)
	}

	b.Handle("/end", endWordleCommand)
	b.Handle("/wordleboard", func(c tele.Context) error { return wordleLeaderboardCommand(c, store) })
	b.Handle(&wordleBoardBtn, func(c tele.Context) error { return wordleLeaderboardButton(c, store) })
	b.Handle("/wordlescore", func(c tele.Context) error { return wordleScoreCommand(c, store) })
}

// TryHandleWordleGuess is called from the bot's OnText handler before anything
// else. It returns true if the message was used as a guess.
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
		return false
	}
	for _, r := range guess {
		if r < 'A' || r > 'Z' {
			return false
		}
	}

	for _, g := range sess.guesses {
		if g == guess {
			sendAndAutoDelete(c, "ye word pehle hi guess ho chuka h 👀")
			return true
		}
	}

	if !IsValidGuess(guess, sess.wordLength) {
		sendAndAutoDelete(c, "wrong spelling h ye sahi word nhi 🤔")
		return true
	}

	sess.guesses = append(sess.guesses, guess)

	if _, err := sess.bot.Send(c.Chat(), wordleBoardText(sess), tele.ModeHTML); err != nil {
		log.Printf("wordle board send failed: %v", err)
	}

	if guess == sess.answer || len(sess.guesses) >= maxWordleGuesses {
		finishWordle(c, sess, guess == sess.answer)
		return true
	}

	resetWordleTimer(sess)
	return true
}

// playerIdentity returns a display name and ID, also for anonymous admins.
func playerIdentity(c tele.Context) (name string, id int64) {
	if sc := c.Message().SenderChat; sc != nil && sc.Title != "" {
		return sc.Title, sc.ID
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
	_, starterID := playerIdentity(c)

	sess := &wordleSession{
		chatID:     chatID,
		answer:     RandomAnswer(wordLength),
		wordLength: wordLength,
		starterID:  starterID,
		bot:        b,
		store:      store,
	}

	sessMu.Lock()
	if _, ok := sessions[chatID]; ok {
		sessMu.Unlock()
		return c.Send("ek game pehle se chal rha h pehle /end karo")
	}
	sessions[chatID] = sess
	sessMu.Unlock()

	sess.mu.Lock()
	resetWordleTimer(sess)
	sess.mu.Unlock()

	return c.Send(fmt.Sprintf("🔤 <b>%d letter game shuru</b>\n\n%d letter ka word likho, %d guess milenge",
		wordLength, wordLength, maxWordleGuesses), tele.ModeHTML)
}

// resetWordleTimer must be called with sess.mu held.
func resetWordleTimer(sess *wordleSession) {
	if sess.timer != nil {
		sess.timer.Stop()
	}
	sess.timer = time.AfterFunc(wordleIdleTimeout, func() {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		if sess.ended {
			return
		}
		sess.ended = true
		removeSession(sess.chatID)

		text := fmt.Sprintf("10 min se koi guess nhi aaya, game khatam ⏳\nword tha: <b>%s</b>", sess.answer)
		if _, err := sess.bot.Send(&tele.Chat{ID: sess.chatID}, text, tele.ModeHTML); err != nil {
			log.Printf("wordle auto-end notify failed: %v", err)
		}
	})
}

func removeSession(chatID int64) {
	sessMu.Lock()
	delete(sessions, chatID)
	sessMu.Unlock()
}

func canEndWordle(c tele.Context, sess *wordleSession) bool {
	if c.Chat().Type == tele.ChatPrivate {
		return true
	}
	if _, uid := playerIdentity(c); uid == sess.starterID {
		return true
	}
	member, err := c.Bot().ChatMemberOf(c.Chat(), c.Sender())
	if err != nil {
		return false
	}
	return member.Role == tele.Creator || member.Role == tele.Administrator
}

func endWordleCommand(c tele.Context) error {
	sessMu.Lock()
	sess, ok := sessions[c.Chat().ID]
	sessMu.Unlock()
	if !ok {
		return c.Send("abhi koi game chal nhi rha")
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.ended {
		return nil
	}
	if !canEndWordle(c, sess) {
		return c.Send("sirf start karne wala ya admin /end kar skta h")
	}
	sess.ended = true
	if sess.timer != nil {
		sess.timer.Stop()
	}
	removeSession(sess.chatID)

	return c.Send(fmt.Sprintf("game end kar diya, word tha: <b>%s</b>", sess.answer), tele.ModeHTML)
}

// finishWordle is called with sess.mu held, so it runs only once per game.
func finishWordle(c tele.Context, sess *wordleSession, won bool) {
	sess.ended = true
	if sess.timer != nil {
		sess.timer.Stop()
	}
	removeSession(sess.chatID)

	if !won {
		_, _ = sess.bot.Send(c.Chat(), fmt.Sprintf("guess khatam 😭 word tha: <b>%s</b>", sess.answer), tele.ModeHTML)
		return
	}

	points := (31 - len(sess.guesses)) + (sess.wordLength-4)*5
	if points < 5 {
		points = 5
	}
	name, uid := playerIdentity(c)
	text := fmt.Sprintf("🏆 <b>winner: %s</b>\n✅ word: <b>%s</b>\n🎯 %d guess me\n⭐ +%d points",
		html.EscapeString(name), sess.answer, len(sess.guesses), points)
	if _, err := sess.bot.Send(c.Chat(), text, tele.ModeHTML); err != nil {
		log.Printf("wordle winner message failed: %v", err)
	}

	if sess.store != nil {
		if err := sess.store.RecordWordleWin(sess.chatID, uid, name, points, sess.wordLength, len(sess.guesses), time.Now()); err != nil {
			log.Printf("wordle win record failed: %v", err)
		}
		if _, err := sess.store.AddCoins(sess.chatID, uid, name, points); err != nil {
			log.Printf("wordle coin award failed: %v", err)
		}
	}
}

// wordleBoardText shows every guess as colour boxes followed by the word.
func wordleBoardText(sess *wordleSession) string {
	var out strings.Builder
	fmt.Fprintf(&out, "<b>%d-letter mode</b>\n\n<i>%d/%d guesses</i>\n\n",
		sess.wordLength, len(sess.guesses), maxWordleGuesses)

	for _, g := range sess.guesses {
		colors := wordleColor(g, sess.answer)
		for i := range colors {
			out.WriteString(emojiFor(colors[i]))
		}
		out.WriteString("  <b>")
		out.WriteString(strings.Join(strings.Split(g, ""), " "))
		out.WriteString("</b>\n")
	}
	return out.String()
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

// wordleColor marks greens first, then yellows from the letters still unused.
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
		colors[i] = "gray"
		for j := 0; j < n; j++ {
			if !used[j] && aa[j] == ag[i] {
				used[j] = true
				colors[i] = "yellow"
				break
			}
		}
	}
	return colors
}

// sendAndAutoDelete replies with a short warning and removes it after a while.
func sendAndAutoDelete(c tele.Context, text string) {
	msg, err := c.Bot().Reply(c.Message(), text)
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

// sinceUnixForPeriod returns when a period starts in IST, or 0 for all time.
func sinceUnixForPeriod(period string) int64 {
	loc := loadISTLocation()
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)

	switch period {
	case "today":
		return today.Unix()
	case "week":
		return today.AddDate(0, 0, -((int(now.Weekday()) + 6) % 7)).Unix()
	case "month":
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc).Unix()
	case "year":
		return time.Date(now.Year(), 1, 1, 0, 0, 0, 0, loc).Unix()
	default:
		return 0
	}
}

type leaderboardArgs struct {
	scope      string // "group" | "global"
	period     string // "today" | "week" | "month" | "year" | "all"
	wordLength int    // 0 = any
}

func parseLeaderboardArgs(args []string) leaderboardArgs {
	out := leaderboardArgs{scope: "global", period: "all"}
	for _, a := range args {
		a = strings.ToLower(strings.TrimSpace(a))
		switch a {
		case "group", "global":
			out.scope = a
		case "today", "week", "month", "year", "all":
			out.period = a
		case "2", "3", "4", "5", "6":
			out.wordLength, _ = strconv.Atoi(a)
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

func lengthLabel(a leaderboardArgs) string {
	if a.wordLength == 0 {
		return "all words"
	}
	return fmt.Sprintf("%d-letter", a.wordLength)
}

func leaderboardView(chat int64, args leaderboardArgs, store *Store) (string, *tele.ReplyMarkup) {
	m := &tele.ReplyMarkup{}
	btn := func(label, scope, period string, selected bool) tele.Btn {
		if selected {
			label = "✅ " + label
		}
		return m.Data(label, wordleBoardBtn.Unique, scope, period, strconv.Itoa(args.wordLength))
	}
	scopeBtn := func(label, scope string) tele.Btn {
		return btn(label, scope, args.period, scope == args.scope)
	}
	periodBtn := func(label, period string) tele.Btn {
		return btn(label, args.scope, period, period == args.period)
	}
	m.Inline(
		m.Row(scopeBtn("This chat", "group"), scopeBtn("Global", "global")),
		m.Row(periodBtn("Today", "today"), periodBtn("Week", "week"), periodBtn("Month", "month")),
		m.Row(periodBtn("Year", "year"), periodBtn("All time", "all")),
	)

	if args.scope == "global" {
		chat = 0
	}
	entries, err := store.WordleLeaderboard(chat, sinceUnixForPeriod(args.period), args.wordLength, 10)
	if err != nil {
		log.Printf("wordle leaderboard failed: %v", err)
		return "leaderboard load nhi hua, thodi der baad try karo", m
	}

	var out strings.Builder
	fmt.Fprintf(&out, "🏆 <b>Leaderboard</b>\n<i>%s, %s, %s</i>\n\n",
		capitalize(args.scope), capitalize(args.period), lengthLabel(args))
	if len(entries) == 0 {
		out.WriteString("abhi tak koi winner nhi, /new se shuru karo")
	}
	medals := []string{"🥇", "🥈", "🥉"}
	for i, e := range entries {
		rank := fmt.Sprintf("%d.", i+1)
		if i < len(medals) {
			rank = medals[i]
		}
		fmt.Fprintf(&out, "%s <b>%s</b> : %d pts (%d wins)\n", rank, html.EscapeString(e.FirstName), e.Points, e.Wins)
	}
	return out.String(), m
}

func wordleLeaderboardCommand(c tele.Context, store *Store) error {
	text, markup := leaderboardView(c.Chat().ID, parseLeaderboardArgs(c.Args()), store)
	return c.Send(text, markup, tele.ModeHTML)
}

func wordleLeaderboardButton(c tele.Context, store *Store) error {
	text, markup := leaderboardView(c.Chat().ID, parseLeaderboardArgs(c.Args()), store)
	_ = c.Respond()
	_ = c.Edit(text, markup, tele.ModeHTML) // errors if nothing changed
	return nil
}

func wordleScoreCommand(c tele.Context, store *Store) error {
	args := parseLeaderboardArgs(c.Args())
	chatID := c.Chat().ID
	if args.scope == "global" {
		chatID = 0
	}

	name, id := c.Sender().FirstName, c.Sender().ID
	if reply := c.Message().ReplyTo; reply != nil && reply.Sender != nil {
		name, id = reply.Sender.FirstName, reply.Sender.ID
	}

	score, err := store.WordleScoreFor(chatID, id, sinceUnixForPeriod(args.period), args.wordLength)
	if err != nil {
		return c.Send("score load nhi hua, thodi der baad try karo")
	}
	if score.Wins == 0 {
		return c.Send(fmt.Sprintf("%s ka abhi koi win nhi h", name))
	}
	return c.Send(fmt.Sprintf("📊 %s\n%s, %s, %s\nPoints: %d\nWins: %d\nRank: #%d",
		name, capitalize(args.scope), capitalize(args.period), lengthLabel(args), score.Points, score.Wins, score.Rank))
}
