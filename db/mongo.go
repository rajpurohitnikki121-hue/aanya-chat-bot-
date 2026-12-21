package db

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"kavya/ai"
)

type MongoStore struct {
	client     *mongo.Client
	collection *mongo.Collection
	besties    *mongo.Collection
}

type MongoMessageDoc struct {
	ChatID    int64     `bson:"chat_id"`
	Role      string    `bson:"role"`
	Content   string    `bson:"content"`
	CreatedAt time.Time `bson:"created_at"`
}

type MongoBestieDoc struct {
	ChatID     int64  `bson:"chat_id"`
	UserID     int64  `bson:"user_id"`
	UserName   string `bson:"user_name"`
	TotalChats int    `bson:"total_chats"`
	Points     int    `bson:"points"`
	Nickname   string `bson:"nickname"`
}

func NewMongoStore(uri, dbName string) (*MongoStore, error) {
	if dbName == "" {
		dbName = "kavya"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	clientOptions := options.Client().ApplyURI(uri)
	client, err := mongo.Connect(ctx, clientOptions)
	if err != nil {
		return nil, fmt.Errorf("mongo connect error: %w", err)
	}

	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, fmt.Errorf("mongo ping error: %w", err)
	}

	db := client.Database(dbName)
	coll := db.Collection("messages")
	besties := db.Collection("besties")

	indexModel := mongo.IndexModel{
		Keys: bson.D{
			{Key: "chat_id", Value: 1},
			{Key: "_id", Value: -1},
		},
	}
	_, _ = coll.Indexes().CreateOne(ctx, indexModel)

	bestieIdx := mongo.IndexModel{
		Keys:    bson.D{{Key: "chat_id", Value: 1}, {Key: "user_id", Value: 1}},
		Options: options.Index().SetUnique(true),
	}
	_, _ = besties.Indexes().CreateOne(ctx, bestieIdx)

	return &MongoStore{
		client:     client,
		collection: coll,
		besties:    besties,
	}, nil
}

func (m *MongoStore) SaveMessage(chatID int64, role, content string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	doc := MongoMessageDoc{
		ChatID:    chatID,
		Role:      role,
		Content:   content,
		CreatedAt: time.Now(),
	}

	_, err := m.collection.InsertOne(ctx, doc)
	return err
}

func (m *MongoStore) GetHistory(chatID int64, limit int) ([]ai.Message, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if limit <= 0 {
		limit = 20
	}

	findOptions := options.Find().
		SetSort(bson.D{{Key: "_id", Value: -1}}).
		SetLimit(int64(limit))

	cursor, err := m.collection.Find(ctx, bson.M{"chat_id": chatID}, findOptions)
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)

	var docs []MongoMessageDoc
	if err := cursor.All(ctx, &docs); err != nil {
		return nil, err
	}

	history := make([]ai.Message, len(docs))
	for i, d := range docs {
		history[len(docs)-1-i] = ai.Message{
			Role:    d.Role,
			Content: d.Content,
		}
	}

	return history, nil
}

func (m *MongoStore) ClearHistory(chatID int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := m.collection.DeleteMany(ctx, bson.M{"chat_id": chatID})
	return err
}

func (m *MongoStore) RecordUserChat(chatID, userID int64, userName string, pointsDelta int) (*BestieStats, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if pointsDelta <= 0 {
		pointsDelta = 1
	}

	setFields := bson.M{}
	if userName != "" {
		setFields["user_name"] = userName
	}

	update := bson.M{
		"$inc": bson.M{
			"total_chats": 1,
			"points":      pointsDelta,
		},
	}
	if len(setFields) > 0 {
		update["$set"] = setFields
	} else {
		update["$setOnInsert"] = bson.M{"user_name": "", "nickname": ""}
	}

	opts := options.FindOneAndUpdate().
		SetUpsert(true).
		SetReturnDocument(options.After)

	var doc MongoBestieDoc
	err := m.besties.FindOneAndUpdate(
		ctx,
		bson.M{"chat_id": chatID, "user_id": userID},
		update,
		opts,
	).Decode(&doc)
	if err != nil {
		return nil, err
	}

	return &BestieStats{
		ChatID:     doc.ChatID,
		UserID:     doc.UserID,
		UserName:   doc.UserName,
		TotalChats: doc.TotalChats,
		Points:     doc.Points,
		Nickname:   doc.Nickname,
	}, nil
}

// GetBesties returns the most active chat partners. chatID == 0 means "all
// chats" — a single global, all-time list combining every chat Ayra is in.
func (m *MongoStore) GetBesties(chatID int64, limit int) ([]BestieStats, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if limit <= 0 {
		limit = 10
	}

	if chatID != 0 {
		opts := options.Find().
			SetSort(bson.D{{Key: "points", Value: -1}, {Key: "total_chats", Value: -1}}).
			SetLimit(int64(limit))

		cursor, err := m.besties.Find(ctx, bson.M{"chat_id": chatID}, opts)
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)

		var docs []MongoBestieDoc
		if err := cursor.All(ctx, &docs); err != nil {
			return nil, err
		}

		out := make([]BestieStats, 0, len(docs))
		for _, d := range docs {
			out = append(out, BestieStats{
				ChatID:     d.ChatID,
				UserID:     d.UserID,
				UserName:   d.UserName,
				TotalChats: d.TotalChats,
				Points:     d.Points,
				Nickname:   d.Nickname,
			})
		}
		return out, nil
	}

	pipeline := mongo.Pipeline{
		{{Key: "$group", Value: bson.M{
			"_id":         "$user_id",
			"user_name":   bson.M{"$last": "$user_name"},
			"nickname":    bson.M{"$last": "$nickname"},
			"total_chats": bson.M{"$sum": "$total_chats"},
			"points":      bson.M{"$sum": "$points"},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "points", Value: -1}, {Key: "total_chats", Value: -1}}}},
		{{Key: "$limit", Value: int64(limit)}},
	}
	cursor, err := m.besties.Aggregate(ctx, pipeline)
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)

	var rows []struct {
		ID         int64  `bson:"_id"`
		UserName   string `bson:"user_name"`
		Nickname   string `bson:"nickname"`
		TotalChats int    `bson:"total_chats"`
		Points     int    `bson:"points"`
	}
	if err := cursor.All(ctx, &rows); err != nil {
		return nil, err
	}

	out := make([]BestieStats, 0, len(rows))
	for _, r := range rows {
		out = append(out, BestieStats{
			UserID:     r.ID,
			UserName:   r.UserName,
			TotalChats: r.TotalChats,
			Points:     r.Points,
			Nickname:   r.Nickname,
		})
	}
	return out, nil
}

func (m *MongoStore) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return m.client.Disconnect(ctx)
}
