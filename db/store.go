package db

import "kavya/ai"

type BestieStats struct {
	ChatID     int64
	UserID     int64
	UserName   string
	TotalChats int
	Points     int
	Nickname   string
}

type Store interface {
	SaveMessage(chatID int64, role, content string) error
	GetHistory(chatID int64, limit int) ([]ai.Message, error)
	ClearHistory(chatID int64) error
	RecordUserChat(chatID, userID int64, userName string, pointsDelta int) (*BestieStats, error)
	GetBesties(chatID int64, limit int) ([]BestieStats, error)
	Close() error
}
