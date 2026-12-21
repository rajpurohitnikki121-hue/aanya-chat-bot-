package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite"

	"kavya/ai"
)

type SQLiteStore struct {
	db *sql.DB
	mu sync.Mutex
}

func NewSQLiteStore(dbPath string) (*SQLiteStore, error) {
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("create db directory: %w", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite db: %w", err)
	}

	schema := `
	CREATE TABLE IF NOT EXISTS messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		chat_id INTEGER NOT NULL,
		role TEXT NOT NULL,
		content TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_chat_messages ON messages(chat_id, id);

	CREATE TABLE IF NOT EXISTS besties (
		chat_id INTEGER NOT NULL,
		user_id INTEGER NOT NULL,
		user_name TEXT NOT NULL DEFAULT '',
		total_chats INTEGER NOT NULL DEFAULT 0,
		points INTEGER NOT NULL DEFAULT 0,
		nickname TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (chat_id, user_id)
	);
	CREATE INDEX IF NOT EXISTS idx_besties_points ON besties(chat_id, points DESC, total_chats DESC);
	`

	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize sqlite schema: %w", err)
	}

	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) SaveMessage(chatID int64, role, content string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	query := `INSERT INTO messages (chat_id, role, content) VALUES (?, ?, ?)`
	_, err := s.db.Exec(query, chatID, role, content)
	return err
}

func (s *SQLiteStore) GetHistory(chatID int64, limit int) ([]ai.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if limit <= 0 {
		limit = 20
	}

	query := `
	SELECT role, content FROM (
		SELECT id, role, content FROM messages 
		WHERE chat_id = ? 
		ORDER BY id DESC 
		LIMIT ?
	) ORDER BY id ASC;
	`

	rows, err := s.db.Query(query, chatID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var history []ai.Message
	for rows.Next() {
		var msg ai.Message
		if err := rows.Scan(&msg.Role, &msg.Content); err != nil {
			return nil, err
		}
		history = append(history, msg)
	}

	return history, rows.Err()
}

func (s *SQLiteStore) ClearHistory(chatID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	query := `DELETE FROM messages WHERE chat_id = ?`
	_, err := s.db.Exec(query, chatID)
	return err
}

func (s *SQLiteStore) RecordUserChat(chatID, userID int64, userName string, pointsDelta int) (*BestieStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if pointsDelta <= 0 {
		pointsDelta = 1
	}

	_, err := s.db.Exec(`
		INSERT INTO besties (chat_id, user_id, user_name, total_chats, points, nickname)
		VALUES (?, ?, ?, 1, ?, '')
		ON CONFLICT(chat_id, user_id) DO UPDATE SET
			user_name = CASE WHEN excluded.user_name != '' THEN excluded.user_name ELSE besties.user_name END,
			total_chats = besties.total_chats + 1,
			points = besties.points + excluded.points
	`, chatID, userID, userName, pointsDelta)
	if err != nil {
		return nil, err
	}

	var st BestieStats
	err = s.db.QueryRow(`
		SELECT chat_id, user_id, user_name, total_chats, points, nickname
		FROM besties WHERE chat_id = ? AND user_id = ?
	`, chatID, userID).Scan(&st.ChatID, &st.UserID, &st.UserName, &st.TotalChats, &st.Points, &st.Nickname)
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// GetBesties returns the most active chat partners. chatID == 0 means "all
// chats" — a single global, all-time list combining every chat Ayra is in.
func (s *SQLiteStore) GetBesties(chatID int64, limit int) ([]BestieStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if limit <= 0 {
		limit = 10
	}

	var rows *sql.Rows
	var err error
	if chatID != 0 {
		rows, err = s.db.Query(`
			SELECT chat_id, user_id, user_name, total_chats, points, nickname
			FROM besties
			WHERE chat_id = ?
			ORDER BY points DESC, total_chats DESC
			LIMIT ?
		`, chatID, limit)
	} else {
		rows, err = s.db.Query(`
			SELECT 0, user_id, MAX(user_name), SUM(total_chats), SUM(points), MAX(nickname)
			FROM besties
			GROUP BY user_id
			ORDER BY SUM(points) DESC, SUM(total_chats) DESC
			LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []BestieStats
	for rows.Next() {
		var st BestieStats
		if err := rows.Scan(&st.ChatID, &st.UserID, &st.UserName, &st.TotalChats, &st.Points, &st.Nickname); err != nil {
			return nil, err
		}
		list = append(list, st)
	}
	return list, rows.Err()
}

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}
