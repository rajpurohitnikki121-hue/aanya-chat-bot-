// Package games holds all the interactive group games (Truth or Dare, Quiz,
// Tic-Tac-Toe) plus the shared coin economy they all pay into.
//
// Game state (whose turn it is, current board, etc.) is kept in memory —
// these are short-lived interactive sessions, not something that needs to
// survive a restart. Coins/leaderboard DO persist, in their own small
// SQLite file (separate from the main chat-history store so this package
// doesn't need to care whether the main store is Mongo or SQLite).
package games

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
	mu sync.Mutex
}

func NewStore(dbPath string) (*Store, error) {
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("create games db directory: %w", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open games db: %w", err)
	}

	schema := `
	CREATE TABLE IF NOT EXISTS coins (
		chat_id INTEGER NOT NULL,
		user_id INTEGER NOT NULL,
		first_name TEXT,
		balance INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (chat_id, user_id)
	);
	CREATE TABLE IF NOT EXISTS wordle_wins (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		chat_id INTEGER NOT NULL,
		user_id INTEGER NOT NULL,
		first_name TEXT,
		points INTEGER NOT NULL,
		word_length INTEGER NOT NULL,
		guesses_used INTEGER NOT NULL,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_wordle_wins_chat ON wordle_wins(chat_id, created_at);
	CREATE INDEX IF NOT EXISTS idx_wordle_wins_user ON wordle_wins(user_id, created_at);
	`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize games schema: %w", err)
	}

	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

// AddCoins credits (or debits, with a negative amount) a user's balance for
// a chat, creating the row if needed, and returns the new balance.
func (s *Store) AddCoins(chatID, userID int64, firstName string, amount int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec(
		`INSERT INTO coins (chat_id, user_id, first_name, balance) VALUES (?, ?, ?, ?)
		 ON CONFLICT(chat_id, user_id) DO UPDATE SET
		   balance = balance + excluded.balance,
		   first_name = excluded.first_name`,
		chatID, userID, firstName, amount,
	)
	if err != nil {
		return 0, err
	}

	var balance int
	err = s.db.QueryRow(
		`SELECT balance FROM coins WHERE chat_id = ? AND user_id = ?`, chatID, userID,
	).Scan(&balance)
	return balance, err
}

func (s *Store) GetBalance(chatID, userID int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var balance int
	err := s.db.QueryRow(
		`SELECT balance FROM coins WHERE chat_id = ? AND user_id = ?`, chatID, userID,
	).Scan(&balance)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return balance, err
}

type LeaderboardEntry struct {
	UserID    int64
	FirstName string
	Balance   int
}

func (s *Store) Leaderboard(chatID int64, limit int) ([]LeaderboardEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if limit <= 0 {
		limit = 10
	}

	rows, err := s.db.Query(
		`SELECT user_id, first_name, balance FROM coins WHERE chat_id = ? ORDER BY balance DESC LIMIT ?`,
		chatID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []LeaderboardEntry
	for rows.Next() {
		var e LeaderboardEntry
		if err := rows.Scan(&e.UserID, &e.FirstName, &e.Balance); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// RecordWordleWin stores one finished Wordle win so the leaderboard/score
// commands can look it up later.
func (s *Store) RecordWordleWin(chatID, userID int64, firstName string, points, wordLength, guessesUsed int, when time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec(
		`INSERT INTO wordle_wins (chat_id, user_id, first_name, points, word_length, guesses_used, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		chatID, userID, firstName, points, wordLength, guessesUsed, when.Unix(),
	)
	return err
}

type WordleLeaderboardEntry struct {
	UserID    int64
	FirstName string
	Points    int
	Wins      int
}

// WordleLeaderboard returns the top scorers. chatID == 0 means "all chats"
// (global); wordLength == 0 means "any length". sinceUnix == 0 means "all time".
func (s *Store) WordleLeaderboard(chatID int64, sinceUnix int64, wordLength, limit int) ([]WordleLeaderboardEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if limit <= 0 {
		limit = 10
	}

	query := `SELECT user_id, first_name, SUM(points) AS total_points, COUNT(*) AS wins
		FROM wordle_wins WHERE 1=1`
	args := []interface{}{}
	if chatID != 0 {
		query += ` AND chat_id = ?`
		args = append(args, chatID)
	}
	if sinceUnix != 0 {
		query += ` AND created_at >= ?`
		args = append(args, sinceUnix)
	}
	if wordLength != 0 {
		query += ` AND word_length = ?`
		args = append(args, wordLength)
	}
	query += ` GROUP BY user_id ORDER BY total_points DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []WordleLeaderboardEntry
	for rows.Next() {
		var e WordleLeaderboardEntry
		// first_name is taken per-row, so carry the latest one used by MAX-ish
		// behavior is unnecessary here since GROUP BY user_id picks a single
		// arbitrary row's first_name in SQLite, which is fine for display.
		if err := rows.Scan(&e.UserID, &e.FirstName, &e.Points, &e.Wins); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

type WordleScore struct {
	Points int
	Wins   int
	Rank   int
}

// WordleScoreFor returns one user's total points, win count, and their rank
// among everyone matching the same chat/time/length filters.
func (s *Store) WordleScoreFor(chatID, userID int64, sinceUnix int64, wordLength int) (*WordleScore, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	where := `WHERE 1=1`
	args := []interface{}{}
	if chatID != 0 {
		where += ` AND chat_id = ?`
		args = append(args, chatID)
	}
	if sinceUnix != 0 {
		where += ` AND created_at >= ?`
		args = append(args, sinceUnix)
	}
	if wordLength != 0 {
		where += ` AND word_length = ?`
		args = append(args, wordLength)
	}

	query := fmt.Sprintf(`
		WITH totals AS (
			SELECT user_id, SUM(points) AS total_points, COUNT(*) AS wins
			FROM wordle_wins %s
			GROUP BY user_id
		), ranked AS (
			SELECT user_id, total_points, wins,
			       RANK() OVER (ORDER BY total_points DESC) AS rnk
			FROM totals
		)
		SELECT total_points, wins, rnk FROM ranked WHERE user_id = ?`, where)
	args = append(args, userID)

	var sc WordleScore
	err := s.db.QueryRow(query, args...).Scan(&sc.Points, &sc.Wins, &sc.Rank)
	if err == sql.ErrNoRows {
		return &WordleScore{}, nil
	}
	if err != nil {
		return nil, err
	}
	return &sc, nil
}
