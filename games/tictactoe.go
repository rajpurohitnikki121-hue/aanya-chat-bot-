package games

import (
	"fmt"

	tele "gopkg.in/telebot.v3"
)

type tttSession struct {
	board      [9]string // "" empty, "X" or "O"
	playerX    int64
	playerXNme string
	playerO    int64
	playerONme string
	turn       string // "X" or "O"
	over       bool
}

var tttSessions = map[int64]*tttSession{} // keyed by chatID

var tttJoinBtn = tele.Btn{Unique: "ttt_join", Text: "🙋 Join as O"}

var tttCellBtns = [9]tele.Btn{
	{Unique: "ttt_cell0"}, {Unique: "ttt_cell1"}, {Unique: "ttt_cell2"},
	{Unique: "ttt_cell3"}, {Unique: "ttt_cell4"}, {Unique: "ttt_cell5"},
	{Unique: "ttt_cell6"}, {Unique: "ttt_cell7"}, {Unique: "ttt_cell8"},
}

func cellLabel(mark string, idx int) string {
	if mark == "" {
		return fmt.Sprintf("%d", idx+1)
	}
	return mark
}

func tttBoardMarkup(sess *tttSession) *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	var rows []tele.Row
	for r := 0; r < 3; r++ {
		var row []tele.Btn
		for c := 0; c < 3; c++ {
			idx := r*3 + c
			btn := tttCellBtns[idx]
			btn.Text = cellLabel(sess.board[idx], idx)
			row = append(row, btn)
		}
		rows = append(rows, m.Row(row...))
	}
	m.Inline(rows...)
	return m
}

func tttStatusText(sess *tttSession) string {
	turnName := sess.playerXNme
	if sess.turn == "O" {
		turnName = sess.playerONme
	}
	return fmt.Sprintf("❌ %s vs ⭕ %s\n\nTurn: %s", sess.playerXNme, sess.playerONme, turnName)
}

// RegisterTicTacToe wires up the /tictactoe command, join button, and cells.
func RegisterTicTacToe(b *tele.Bot, store *Store) {
	b.Handle("/tictactoe", func(c tele.Context) error {
		chatID := c.Chat().ID
		sess := &tttSession{
			playerX:    c.Sender().ID,
			playerXNme: c.Sender().FirstName,
			turn:       "X",
		}
		tttSessions[chatID] = sess

		m := &tele.ReplyMarkup{}
		m.Inline(m.Row(tttJoinBtn))
		return c.Send(fmt.Sprintf("%s ne Tic-Tac-Toe start kiya! Dusra player join kare 👇", sess.playerXNme), m)
	})

	b.Handle(&tttJoinBtn, func(c tele.Context) error {
		chatID := c.Chat().ID
		sess, ok := tttSessions[chatID]
		if !ok || sess.playerO != 0 {
			return c.Respond(&tele.CallbackResponse{Text: "Koi game join karne layak nahi hai abhi"})
		}
		if c.Sender().ID == sess.playerX {
			return c.Respond(&tele.CallbackResponse{Text: "Khud se khud nahi khel sakte 😅"})
		}
		sess.playerO = c.Sender().ID
		sess.playerONme = c.Sender().FirstName
		return c.Edit(tttStatusText(sess), tttBoardMarkup(sess))
	})

	for i := range tttCellBtns {
		idx := i
		b.Handle(&tttCellBtns[idx], func(c tele.Context) error {
			return handleTttCell(c, store, idx)
		})
	}
}

func handleTttCell(c tele.Context, store *Store, idx int) error {
	chatID := c.Chat().ID
	sess, ok := tttSessions[chatID]
	if !ok || sess.over || sess.playerO == 0 {
		return c.Respond(&tele.CallbackResponse{Text: "Game active nahi hai"})
	}

	var mySymbol string
	if c.Sender().ID == sess.playerX {
		mySymbol = "X"
	} else if c.Sender().ID == sess.playerO {
		mySymbol = "O"
	} else {
		return c.Respond(&tele.CallbackResponse{Text: "Tum is game mein nahi ho"})
	}

	if mySymbol != sess.turn {
		return c.Respond(&tele.CallbackResponse{Text: "Tumhari turn nahi hai abhi"})
	}
	if sess.board[idx] != "" {
		return c.Respond(&tele.CallbackResponse{Text: "Ye cell already filled hai"})
	}

	sess.board[idx] = mySymbol

	if winner := tttCheckWinner(sess.board); winner != "" {
		sess.over = true
		winnerID, winnerName := sess.playerX, sess.playerXNme
		if winner == "O" {
			winnerID, winnerName = sess.playerO, sess.playerONme
		}
		newBalance, _ := store.AddCoins(chatID, winnerID, winnerName, 20)
		text := fmt.Sprintf("🎉 %s jeet gaye!\n+20 coins 🪙 (total: %d)", winnerName, newBalance)
		return c.Edit(text, tttBoardMarkup(sess))
	}

	if tttBoardFull(sess.board) {
		sess.over = true
		_, _ = store.AddCoins(chatID, sess.playerX, sess.playerXNme, 5)
		_, _ = store.AddCoins(chatID, sess.playerO, sess.playerONme, 5)
		return c.Edit("🤝 Draw! Dono ko +5 coins 🪙", tttBoardMarkup(sess))
	}

	if sess.turn == "X" {
		sess.turn = "O"
	} else {
		sess.turn = "X"
	}
	return c.Edit(tttStatusText(sess), tttBoardMarkup(sess))
}

func tttBoardFull(board [9]string) bool {
	for _, cell := range board {
		if cell == "" {
			return false
		}
	}
	return true
}

func tttCheckWinner(board [9]string) string {
	lines := [][3]int{
		{0, 1, 2}, {3, 4, 5}, {6, 7, 8}, // rows
		{0, 3, 6}, {1, 4, 7}, {2, 5, 8}, // cols
		{0, 4, 8}, {2, 4, 6}, // diagonals
	}
	for _, line := range lines {
		a, bPos, cPos := line[0], line[1], line[2]
		if board[a] != "" && board[a] == board[bPos] && board[a] == board[cPos] {
			return board[a]
		}
	}
	return ""
}
