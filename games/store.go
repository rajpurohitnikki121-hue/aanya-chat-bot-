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
