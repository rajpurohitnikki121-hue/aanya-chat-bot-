// Package db defines the chat-history storage interface the bot talks to,
// with two implementations: MongoStore (MongoDB Atlas, used when MONGO_URI
// is set) and SQLiteStore (local file, used otherwise). The bot code only
// ever depends on this interface, never on either implementation directly.
package db

import "kavya/ai"

type Store interface {
	SaveMessage(chatID int64, role, content string) error
	GetHistory(chatID int64, limit int) ([]ai.Message, error)
	ClearHistory(chatID int64) error
	Close() error
}
