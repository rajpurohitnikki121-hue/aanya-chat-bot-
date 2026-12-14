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
	"sort"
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
	GameMsgs  []*tele.Message
	UpdatedAt time.Time
}

var (
	snakeMu    sync.Mutex
	snakeGames = make(map[int64]*snakeGame)
	snakeRng   = rand.New(rand.NewSource(time.Now().UnixNano()))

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

func trackSnakeMsg(chatID int64, msg *tele.Message) {
	if msg == nil {
		return
	}
	snakeMu.Lock()
	if g, ok := snakeGames[chatID]; ok {
		g.BoardMsg = msg
		g.GameMsgs = append(g.GameMsgs, msg)
	}
	snakeMu.Unlock()
}

func deleteMessagesList(c tele.Context, msgs []*tele.Message) {
	if c == nil || c.Bot() == nil {
		return
	}
	for _, m := range msgs {
		if m != nil {
			_ = c.Bot().Delete(m)
		}
	}
}

func sendNewBoardAfterOld(c tele.Context, chatID int64, oldBoard *tele.Message, caption string, imgBytes []byte, markup *tele.ReplyMarkup) error {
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

	if err == nil && sent != nil {
		trackSnakeMsg(chatID, sent)
		if oldBoard != nil && c.Bot() != nil {
			_ = c.Bot().Delete(oldBoard)
		}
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
	var oldMsgs []*tele.Message
	if prev, ok := snakeGames[chatID]; ok {
		oldMsgs = append(oldMsgs, prev.GameMsgs...)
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

	err := sendNewBoardAfterOld(c, chatID, nil, caption, imgBytes, snakeLobbyMarkup())
	deleteMessagesList(c, oldMsgs)
	return err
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

	oldBoard := g.BoardMsg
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
	return sendNewBoardAfterOld(c, chatID, oldBoard, caption, imgBytes, snakeLobbyMarkup())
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
		return c.Respond(&tele.CallbackResponse{Text: "Game pehle hi start hai"})
	}
	if len(g.Players) < 2 {
		snakeMu.Unlock()
		return c.Respond(&tele.CallbackResponse{Text: "Kam se kam 2 players chahiye game start karne ke liye"})
	}
	if senderID != g.HostID {
		snakeMu.Unlock()
		return c.Respond(&tele.CallbackResponse{Text: "Sirf host game start kar sakta hai"})
	}

	oldBoard := g.BoardMsg
	g.Started = true
	g.TurnIdx = 0
	g.LastEvent = fmt.Sprintf("Game shuru! Turn: %s", g.Players[0].Name)
	g.UpdatedAt = time.Now()
	caption := snakeCaptionText(g)
	imgBytes, _ := renderSnakeBoard(g)
	snakeMu.Unlock()

	_ = c.Respond(&tele.CallbackResponse{Text: "Game started!"})
	return sendNewBoardAfterOld(c, chatID, oldBoard, caption, imgBytes, snakeActiveMarkup())
}

func handleSnakeLeave(c tele.Context) error {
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

	idx := -1
	var leftName string
	for i, p := range g.Players {
		if p.ID == senderID {
			idx = i
			leftName = p.Name
			break
		}
	}
	if idx == -1 {
		snakeMu.Unlock()
		return c.Respond(&tele.CallbackResponse{Text: "Tum lobby mein nahi ho"})
	}

	oldBoard := g.BoardMsg
	g.Players = append(g.Players[:idx], g.Players[idx+1:]...)
	if len(g.Players) == 0 {
		allMsgs := append([]*tele.Message{}, g.GameMsgs...)
		delete(snakeGames, chatID)
		snakeMu.Unlock()

		_ = c.Respond(&tele.CallbackResponse{Text: "Lobby closed"})
		sent, err := c.Bot().Send(c.Chat(), "🎲 Snake & Ladder lobby band ho gayi (koi player nahi bacha).")
		_ = sent
		deleteMessagesList(c, allMsgs)
		return err
	}
	if g.TurnIdx >= len(g.Players) {
		g.TurnIdx = 0
	}
	if g.HostID == senderID {
		g.HostID = g.Players[0].ID
	}
	g.LastEvent = fmt.Sprintf("%s left the game", leftName)
	g.UpdatedAt = time.Now()
	caption := snakeCaptionText(g)
	imgBytes, _ := renderSnakeBoard(g)
	markup := snakeLobbyMarkup()
	if g.Started {
		markup = snakeActiveMarkup()
	}
	snakeMu.Unlock()

	_ = c.Respond(&tele.CallbackResponse{Text: "Left lobby"})
	return sendNewBoardAfterOld(c, chatID, oldBoard, caption, imgBytes, markup)
}

func handleSnakeCancel(c tele.Context) error {
	if c.Sender() == nil || c.Chat() == nil {
		return nil
	}
	chatID := c.Chat().ID
	senderID := c.Sender().ID

	snakeMu.Lock()
	g, ok := snakeGames[chatID]
	if !ok {
		snakeMu.Unlock()
		return c.Respond(&tele.CallbackResponse{Text: "Koi lobby nahi hai"})
	}
	if senderID != g.HostID {
		snakeMu.Unlock()
		return c.Respond(&tele.CallbackResponse{Text: "Sirf host lobby cancel kar sakta hai"})
	}
	allMsgs := append([]*tele.Message{}, g.GameMsgs...)
	delete(snakeGames, chatID)
	snakeMu.Unlock()

	_ = c.Respond(&tele.CallbackResponse{Text: "Lobby cancelled"})
	err := c.Send("❌ Snake & Ladder lobby cancel kar di gayi.")
	deleteMessagesList(c, allMsgs)
	return err
}

func handleSnakeRoll(c tele.Context, store *Store) error {
	if c.Sender() == nil || c.Chat() == nil {
		return nil
	}
	chatID := c.Chat().ID
	senderID := c.Sender().ID

	snakeMu.Lock()
	g, ok := snakeGames[chatID]
	if !ok || !g.Started || g.Over || len(g.Players) == 0 {
		snakeMu.Unlock()
		return c.Respond(&tele.CallbackResponse{Text: "Koi active game nahi chal raha"})
	}
	cur := g.Players[g.TurnIdx]
	if cur.ID != senderID {
		snakeMu.Unlock()
		return c.Respond(&tele.CallbackResponse{Text: fmt.Sprintf("Abhi %s ki turn hai!", cur.Name)})
	}
	oldBoard := g.BoardMsg
	snakeMu.Unlock()

	_ = c.Respond(&tele.CallbackResponse{Text: "Rolling dice..."})

	diceMsg, diceErr := c.Bot().Send(c.Chat(), tele.Dice{Type: "🎲"})
	if diceErr == nil && diceMsg != nil {
		snakeMu.Lock()
		if curG, exists := snakeGames[chatID]; exists {
			curG.GameMsgs = append(curG.GameMsgs, diceMsg)
		}
		snakeMu.Unlock()
	}

	roll := snakeRng.Intn(6) + 1
	if diceErr == nil && diceMsg != nil && diceMsg.Dice != nil && diceMsg.Dice.Value >= 1 && diceMsg.Dice.Value <= 6 {
		roll = diceMsg.Dice.Value
		time.Sleep(2200 * time.Millisecond)
	}

	snakeMu.Lock()
	g, ok = snakeGames[chatID]
	if !ok || !g.Started || g.Over || len(g.Players) == 0 {
		snakeMu.Unlock()
		return nil
	}

	cur = g.Players[g.TurnIdx]
	g.LastRoll = roll
	startPos := cur.Pos
	targetPos := startPos + roll

	if targetPos > 100 {
		g.LastEvent = fmt.Sprintf("%s rolled %d (100 se aage nikal gaye, %d par ruke)", cur.Name, roll, cur.Pos)
		g.TurnIdx = (g.TurnIdx + 1) % len(g.Players)
	} else {
		cur.Pos = targetPos
		event := fmt.Sprintf("%s rolled %d -> %d", cur.Name, roll, cur.Pos)
		if dest, isLadder := snakeLadders[cur.Pos]; isLadder {
			cur.Pos = dest
			event = fmt.Sprintf("%s rolled %d -> Ladder! Climbed to %d 🪜", cur.Name, roll, cur.Pos)
		} else if dest, isSnake := snakeSnakes[cur.Pos]; isSnake {
			cur.Pos = dest
			event = fmt.Sprintf("%s rolled %d -> Snake! Slid down to %d 🐍", cur.Name, roll, cur.Pos)
		}
		g.LastEvent = event

		if cur.Pos == 100 {
			g.Over = true
			winner := cur
			playersSnapshot := append([]*snakePlayer{}, g.Players...)
			allMsgs := append([]*tele.Message{}, g.GameMsgs...)
			delete(snakeGames, chatID)
			snakeMu.Unlock()

			lbText := buildSnakeLeaderboard(c, store, chatID, winner, playersSnapshot)
			err := c.Send(lbText)
			deleteMessagesList(c, allMsgs)
			return err
		}

		if roll != 6 {
			g.TurnIdx = (g.TurnIdx + 1) % len(g.Players)
		} else {
			g.LastEvent += " (6 aaya, bonus turn!)"
		}
	}

	g.UpdatedAt = time.Now()
	caption := snakeCaptionText(g)
	imgBytes, _ := renderSnakeBoard(g)
	snakeMu.Unlock()

	return sendNewBoardAfterOld(c, chatID, oldBoard, caption, imgBytes, snakeActiveMarkup())
}

func buildSnakeLeaderboard(c tele.Context, store *Store, chatID int64, winner *snakePlayer, players []*snakePlayer) string {
	type row struct {
		p      *snakePlayer
		won    bool
		delta  int64
		points int64
	}

	rows := make([]row, 0, len(players))
	for _, p := range players {
		isWin := winner != nil && p.ID == winner.ID
		var delta int64 = -10
		if isWin {
			delta = 30
		}
		var bal int64
		if store != nil {
			bal, _ = store.AddCoins(chatID, p.ID, p.Name, delta)
		}
		rows = append(rows, row{
			p:      p,
			won:    isWin,
			delta:  delta,
			points: bal,
		})
	}

	sort.Slice(rows, func(i, j int) bool {
		if rows[i].won != rows[j].won {
			return rows[i].won
		}
		if rows[i].p.Pos != rows[j].p.Pos {
			return rows[i].p.Pos > rows[j].p.Pos
		}
		return rows[i].points > rows[j].points
	})

	var b strings.Builder
	b.WriteString("🏁 SNAKE & LADDER — FINAL LEADERBOARD\n")
	if winner != nil {
		b.WriteString(fmt.Sprintf("🏆 Winner: %s %s (+30 points)\n\n", winner.Emoji, winner.Name))
	}

	medals := []string{"🥇", "🥈", "🥉", "4️⃣"}
	for i, r := range rows {
		medal := medals[i%len(medals)]
		status := "LOSS (-10)"
		if r.won {
			status = "WIN (+30)"
		}
		if store != nil {
			b.WriteString(fmt.Sprintf("%s %s %s — %s | Sq %d | Points: %d 🪙\n", medal, r.p.Emoji, r.p.Name, status, r.p.Pos, r.points))
		} else {
			b.WriteString(fmt.Sprintf("%s %s %s — %s | Sq %d\n", medal, r.p.Emoji, r.p.Name, status, r.p.Pos))
		}
	}
	return b.String()
}

func snakeLobbyMarkup() *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	m.Inline(
		m.Row(snakeJoinBtn, snakeStartBtn),
		m.Row(snakeLeaveBtn, snakeCancelBtn),
	)
	return m
}

func snakeActiveMarkup() *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	m.Inline(
		m.Row(snakeRollBtn),
		m.Row(snakeLeaveBtn),
	)
	return m
}

func snakeCaptionText(g *snakeGame) string {
	var b strings.Builder
	if !g.Started {
		b.WriteString("🐍🪜 SNAKE & LADDER — LOBBY\n")
	} else if g.Over {
		b.WriteString("🏆 SNAKE & LADDER — FINISHED\n")
	} else {
		b.WriteString("🐍🪜 SNAKE & LADDER — LIVE\n")
	}
	b.WriteString(fmt.Sprintf("Players: %d/4 (min 2)\n", len(g.Players)))
	for _, p := range g.Players {
		b.WriteString(fmt.Sprintf("%s %s — Square %d\n", p.Emoji, p.Name, p.Pos))
	}
	if g.Started && !g.Over && len(g.Players) > 0 {
		cur := g.Players[g.TurnIdx]
		b.WriteString(fmt.Sprintf("\n🎯 Turn: %s %s\n", cur.Emoji, cur.Name))
	}
	b.WriteString("📢 " + g.LastEvent)
	return b.String()
}

func safeName(first, user string) string {
	if strings.TrimSpace(first) != "" {
		return strings.TrimSpace(first)
	}
	if strings.TrimSpace(user) != "" {
		return strings.TrimSpace(user)
	}
	return "Player"
}

func squareCenter(sq, cellSize, pad int) (int, int) {
	if sq < 1 {
		sq = 1
	}
	if sq > 100 {
		sq = 100
	}
	idx := sq - 1
	rowFromBottom := idx / 10
	colInRow := idx % 10
	var col int
	if rowFromBottom%2 == 0 {
		col = colInRow
	} else {
		col = 9 - colInRow
	}
	rowFromTop := 9 - rowFromBottom
	cx := pad + col*cellSize + cellSize/2
	cy := pad + rowFromTop*cellSize + cellSize/2
	return cx, cy
}

func renderSnakeBoard(g *snakeGame) ([]byte, error) {
	const cell = 60
	const pad = 16
	size := pad*2 + cell*10

	img := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{245, 247, 250, 255}}, image.Point{}, draw.Src)

	cellPalette := []color.RGBA{
		{255, 238, 214, 255},
		{218, 242, 255, 255},
		{226, 250, 228, 255},
		{255, 226, 236, 255},
	}

	for r := 0; r < 10; r++ {
		for c := 0; c < 10; c++ {
			x0 := pad + c*cell
			y0 := pad + r*cell
			rect := image.Rect(x0, y0, x0+cell, y0+cell)
			bg := cellPalette[(r+c)%len(cellPalette)]
			draw.Draw(img, rect, &image.Uniform{bg}, image.Point{}, draw.Src)
			drawRectBorder(img, rect, color.RGBA{180, 188, 198, 255})
		}
	}

	for fromSq, toSq := range snakeLadders {
		x1, y1 := squareCenter(fromSq, cell, pad)
		x2, y2 := squareCenter(toSq, cell, pad)
		drawLineThick(img, x1-6, y1, x2-6, y2, 3, color.RGBA{165, 95, 35, 255})
		drawLineThick(img, x1+6, y1, x2+6, y2, 3, color.RGBA{165, 95, 35, 255})
		steps := 6
		for s := 1; s < steps; s++ {
			t := float64(s) / float64(steps)
			rx := int(float64(x1) + t*float64(x2-x1))
			ry := int(float64(y1) + t*float64(y2-y1))
			drawLineThick(img, rx-6, ry, rx+6, ry, 2, color.RGBA{195, 125, 55, 255})
		}
	}

	for headSq, tailSq := range snakeSnakes {
		x1, y1 := squareCenter(headSq, cell, pad)
		x2, y2 := squareCenter(tailSq, cell, pad)
		drawWaveLine(img, x1, y1, x2, y2, 4, color.RGBA{210, 45, 75, 255})
		drawFilledCircle(img, x1, y1, 7, color.RGBA{150, 20, 45, 255})
	}

	offsets := [][2]int{
		{-10, -10},
		{10, -10},
		{-10, 10},
		{10, 10},
	}
	for i, p := range g.Players {
		cx, cy := squareCenter(p.Pos, cell, pad)
		ox, oy := offsets[i%len(offsets)][0], offsets[i%len(offsets)][1]
		drawFilledCircle(img, cx+ox, cy+oy, 11, p.Color)
		drawCircleBorder(img, cx+ox, cy+oy, 11, color.RGBA{255, 255, 255, 255})
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func drawRectBorder(img *image.RGBA, r image.Rectangle, col color.RGBA) {
	for x := r.Min.X; x < r.Max.X; x++ {
		img.SetRGBA(x, r.Min.Y, col)
		img.SetRGBA(x, r.Max.Y-1, col)
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		img.SetRGBA(r.Min.X, y, col)
		img.SetRGBA(r.Max.X-1, y, col)
	}
}

func drawFilledCircle(img *image.RGBA, cx, cy, rad int, col color.RGBA) {
	for dy := -rad; dy <= rad; dy++ {
		for dx := -rad; dx <= rad; dx++ {
			if dx*dx+dy*dy <= rad*rad {
				img.SetRGBA(cx+dx, cy+dy, col)
			}
		}
	}
}

func drawCircleBorder(img *image.RGBA, cx, cy, rad int, col color.RGBA) {
	steps := rad * 8
	if steps < 24 {
		steps = 24
	}
	for i := 0; i < steps; i++ {
		ang := 2 * math.Pi * float64(i) / float64(steps)
		x := cx + int(math.Round(float64(rad)*math.Cos(ang)))
		y := cy + int(math.Round(float64(rad)*math.Sin(ang)))
		img.SetRGBA(x, y, col)
	}
}

func drawLineThick(img *image.RGBA, x1, y1, x2, y2, thick int, col color.RGBA) {
	dx := float64(x2 - x1)
	dy := float64(y2 - y1)
	dist := math.Hypot(dx, dy)
	if dist == 0 {
		drawFilledCircle(img, x1, y1, thick, col)
		return
	}
	steps := int(dist * 2)
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		px := int(math.Round(float64(x1) + t*dx))
		py := int(math.Round(float64(y1) + t*dy))
		for oy := -thick / 2; oy <= thick/2; oy++ {
			for ox := -thick / 2; ox <= thick/2; ox++ {
				img.SetRGBA(px+ox, py+oy, col)
			}
		}
	}
}

func drawWaveLine(img *image.RGBA, x1, y1, x2, y2, thick int, col color.RGBA) {
	dx := float64(x2 - x1)
	dy := float64(y2 - y1)
	dist := math.Hypot(dx, dy)
	if dist == 0 {
		return
	}
	nx := -dy / dist
	ny := dx / dist
	steps := int(dist * 2)
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		wave := math.Sin(t*math.Pi*4) * 7.0
		px := int(math.Round(float64(x1) + t*dx + nx*wave))
		py := int(math.Round(float64(y1) + t*dy + ny*wave))
		for oy := -thick / 2; oy <= thick/2; oy++ {
			for ox := -thick / 2; ox <= thick/2; ox++ {
				img.SetRGBA(px+ox, py+oy, col)
			}
		}
	}
}
