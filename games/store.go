// Package games holds all the interactive group games (Truth or Dare, Quiz,
// Tic-Tac-Toe, Wordle, Snake & Ladder) plus the shared coin economy they all
// pay into.
//
// Game state (whose turn it is, current board, etc.) is kept in memory —
// these are short-lived interactive sessions, not something that needs to
// survive a restart. Coins/leaderboard/Wordle wins DO need to persist.
//
// If a MongoDB URI is available (NewMongoStore), that's used so the data
// survives Render redeploys. Otherwise it falls back to a small local
// SQLite file (NewStore) — note that on most free hosts that file lives on
// an ephemeral disk and gets wiped on every redeploy, so Mongo is strongly
// preferred whenever it's configured.
package games

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
	mu sync.Mutex

	// Mongo mode: non-nil when this Store is backed by MongoDB instead of
	// the local SQLite file.
	client     *mongo.Client
	coins      *mongo.Collection
	wordleWins *mongo.Collection
}

func (s *Store) isMongo() bool {
	return s.coins != nil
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

// NewMongoStore backs the coin economy and Wordle wins with MongoDB
// instead of a local SQLite file, so the data survives redeploys on hosts
// with an ephemeral filesystem (like Render's free tier).
func NewMongoStore(uri, dbName string) (*Store, error) {
	if dbName == "" {
		dbName = "kavya"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("games mongo connect error: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, fmt.Errorf("games mongo ping error: %w", err)
	}

	database := client.Database(dbName)
	coins := database.Collection("game_coins")
	wordleWins := database.Collection("game_wordle_wins")

	_, _ = coins.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "chat_id", Value: 1}, {Key: "user_id", Value: 1}},
		Options: options.Index().SetUnique(true),
	})
	_, _ = wordleWins.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "chat_id", Value: 1}, {Key: "created_at", Value: 1}},
	})
	_, _ = wordleWins.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "user_id", Value: 1}, {Key: "created_at", Value: 1}},
	})

	return &Store{client: client, coins: coins, wordleWins: wordleWins}, nil
}

func (s *Store) Close() error {
	if s.isMongo() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return s.client.Disconnect(ctx)
	}
	return s.db.Close()
}

type coinDoc struct {
	ChatID    int64  `bson:"chat_id"`
	UserID    int64  `bson:"user_id"`
	FirstName string `bson:"first_name"`
	Balance   int    `bson:"balance"`
}

// AddCoins credits (or debits, with a negative amount) a user's balance for
// a chat, creating the row if needed, and returns the new balance.
func (s *Store) AddCoins(chatID, userID int64, firstName string, amount int) (int, error) {
	if s.isMongo() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		update := bson.M{"$inc": bson.M{"balance": amount}}
		if firstName != "" {
			update["$set"] = bson.M{"first_name": firstName}
		}
		opts := options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)
		var doc coinDoc
		err := s.coins.FindOneAndUpdate(ctx, bson.M{"chat_id": chatID, "user_id": userID}, update, opts).Decode(&doc)
		if err != nil {
			return 0, err
		}
		return doc.Balance, nil
	}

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
	if s.isMongo() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var doc coinDoc
		err := s.coins.FindOne(ctx, bson.M{"chat_id": chatID, "user_id": userID}).Decode(&doc)
		if err == mongo.ErrNoDocuments {
			return 0, nil
		}
		return doc.Balance, err
	}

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

// Leaderboard returns the top coin balances. chatID == 0 means "all chats"
// (a global, all-time leaderboard) — same convention as WordleLeaderboard.
func (s *Store) Leaderboard(chatID int64, limit int) ([]LeaderboardEntry, error) {
	if limit <= 0 {
		limit = 10
	}

	if s.isMongo() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if chatID != 0 {
			opts := options.Find().SetSort(bson.D{{Key: "balance", Value: -1}}).SetLimit(int64(limit))
			cursor, err := s.coins.Find(ctx, bson.M{"chat_id": chatID}, opts)
			if err != nil {
				return nil, err
			}
			defer cursor.Close(ctx)
			var docs []coinDoc
			if err := cursor.All(ctx, &docs); err != nil {
				return nil, err
			}
			out := make([]LeaderboardEntry, 0, len(docs))
			for _, d := range docs {
				out = append(out, LeaderboardEntry{UserID: d.UserID, FirstName: d.FirstName, Balance: d.Balance})
			}
			return out, nil
		}

		pipeline := mongo.Pipeline{
			{{Key: "$group", Value: bson.M{
				"_id":        "$user_id",
				"first_name": bson.M{"$last": "$first_name"},
				"balance":    bson.M{"$sum": "$balance"},
			}}},
			{{Key: "$sort", Value: bson.D{{Key: "balance", Value: -1}}}},
			{{Key: "$limit", Value: int64(limit)}},
		}
		cursor, err := s.coins.Aggregate(ctx, pipeline)
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []struct {
			ID        int64  `bson:"_id"`
			FirstName string `bson:"first_name"`
			Balance   int    `bson:"balance"`
		}
		if err := cursor.All(ctx, &rows); err != nil {
			return nil, err
		}
		out := make([]LeaderboardEntry, 0, len(rows))
		for _, r := range rows {
			out = append(out, LeaderboardEntry{UserID: r.ID, FirstName: r.FirstName, Balance: r.Balance})
		}
		return out, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var rows *sql.Rows
	var err error
	if chatID != 0 {
		rows, err = s.db.Query(
			`SELECT user_id, first_name, balance FROM coins WHERE chat_id = ? ORDER BY balance DESC LIMIT ?`,
			chatID, limit,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT user_id, MAX(first_name), SUM(balance) AS total FROM coins GROUP BY user_id ORDER BY total DESC LIMIT ?`,
			limit,
		)
	}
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

type wordleWinDoc struct {
	ChatID      int64  `bson:"chat_id"`
	UserID      int64  `bson:"user_id"`
	FirstName   string `bson:"first_name"`
	Points      int    `bson:"points"`
	WordLength  int    `bson:"word_length"`
	GuessesUsed int    `bson:"guesses_used"`
	CreatedAt   int64  `bson:"created_at"`
}

// RecordWordleWin stores one finished Wordle win so the leaderboard/score
// commands can look it up later.
func (s *Store) RecordWordleWin(chatID, userID int64, firstName string, points, wordLength, guessesUsed int, when time.Time) error {
	if s.isMongo() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := s.wordleWins.InsertOne(ctx, wordleWinDoc{
			ChatID: chatID, UserID: userID, FirstName: firstName,
			Points: points, WordLength: wordLength, GuessesUsed: guessesUsed,
			CreatedAt: when.Unix(),
		})
		return err
	}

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
	if limit <= 0 {
		limit = 10
	}

	if s.isMongo() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		match := bson.M{}
		if chatID != 0 {
			match["chat_id"] = chatID
		}
		if sinceUnix != 0 {
			match["created_at"] = bson.M{"$gte": sinceUnix}
		}
		if wordLength != 0 {
			match["word_length"] = wordLength
		}

		pipeline := mongo.Pipeline{
			{{Key: "$match", Value: match}},
			{{Key: "$group", Value: bson.M{
				"_id":        "$user_id",
				"first_name": bson.M{"$last": "$first_name"},
				"points":     bson.M{"$sum": "$points"},
				"wins":       bson.M{"$sum": 1},
			}}},
			{{Key: "$sort", Value: bson.D{{Key: "points", Value: -1}}}},
			{{Key: "$limit", Value: int64(limit)}},
		}
		cursor, err := s.wordleWins.Aggregate(ctx, pipeline)
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []struct {
			ID        int64  `bson:"_id"`
			FirstName string `bson:"first_name"`
			Points    int    `bson:"points"`
			Wins      int    `bson:"wins"`
		}
		if err := cursor.All(ctx, &rows); err != nil {
			return nil, err
		}
		out := make([]WordleLeaderboardEntry, 0, len(rows))
		for _, r := range rows {
			out = append(out, WordleLeaderboardEntry{UserID: r.ID, FirstName: r.FirstName, Points: r.Points, Wins: r.Wins})
		}
		return out, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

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
	// Rank is computed by pulling a generously large leaderboard slice and
	// locating the user in it — simplest approach that works the same way
	// whether we're on Mongo or SQLite.
	list, err := s.WordleLeaderboard(chatID, sinceUnix, wordLength, 100000)
	if err != nil {
		return nil, err
	}
	for i, e := range list {
		if e.UserID == userID {
			return &WordleScore{Points: e.Points, Wins: e.Wins, Rank: i + 1}, nil
		}
	}
	return &WordleScore{}, nil
}
