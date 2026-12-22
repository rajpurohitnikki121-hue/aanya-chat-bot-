package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	tele "gopkg.in/telebot.v3"
)

const sudoFile = "data/sudo.json"

var (
	sudoMu   sync.Mutex
	sudoIDs  = map[int64]bool{}
	sudoColl *mongo.Collection
)

// loadSudo loads the extra trusted-user list (besides the single OWNER_ID)
// from Mongo when configured, else from a local JSON file. Like other local
// files this resets on redeploy without MONGO_URI (same caveat as
// games/store.go's SQLite fallback).
func (kb *KavyaBot) loadSudo() {
	if kb.cfg.MongoURI != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := mongo.Connect(ctx, options.Client().ApplyURI(kb.cfg.MongoURI))
		if err != nil {
			log.Printf("Sudo: mongo connect failed, falling back to local file: %v", err)
		} else {
			sudoColl = client.Database("kavya").Collection("sudo_users")
			cur, cErr := sudoColl.Find(ctx, bson.M{})
			if cErr == nil {
				for cur.Next(ctx) {
					var doc struct {
						ID int64 `bson:"_id"`
					}
					if cur.Decode(&doc) == nil {
						sudoMu.Lock()
						sudoIDs[doc.ID] = true
						sudoMu.Unlock()
					}
				}
				_ = cur.Close(ctx)
			}
			return
		}
	}

	data, err := os.ReadFile(sudoFile)
	if err != nil {
		return
	}
	var ids []int64
	if json.Unmarshal(data, &ids) == nil {
		sudoMu.Lock()
		for _, id := range ids {
			sudoIDs[id] = true
		}
		sudoMu.Unlock()
	}
}

func writeSudoFile() {
	sudoMu.Lock()
	ids := make([]int64, 0, len(sudoIDs))
	for id := range sudoIDs {
		ids = append(ids, id)
	}
	sudoMu.Unlock()

	data, err := json.Marshal(ids)
	if err != nil {
		return
	}
	_ = os.MkdirAll("data", 0o755)
	_ = os.WriteFile(sudoFile, data, 0o644)
}

// isSudo reports whether userID is the bot owner or has been granted sudo access.
func (kb *KavyaBot) isSudo(userID int64) bool {
	if kb.cfg.OwnerID != 0 && userID == kb.cfg.OwnerID {
		return true
	}
	sudoMu.Lock()
	ok := sudoIDs[userID]
	sudoMu.Unlock()
	return ok
}

func (kb *KavyaBot) addSudo(id int64) {
	sudoMu.Lock()
	sudoIDs[id] = true
	sudoMu.Unlock()

	if sudoColl != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = sudoColl.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"_id": id}}, options.Update().SetUpsert(true))
		return
	}
	writeSudoFile()
}

func (kb *KavyaBot) removeSudo(id int64) {
	sudoMu.Lock()
	delete(sudoIDs, id)
	sudoMu.Unlock()

	if sudoColl != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = sudoColl.DeleteOne(ctx, bson.M{"_id": id})
		return
	}
	writeSudoFile()
}

// registerSudo wires up /sudo add|remove|list — owner-only, lets the owner
// grant other trusted Telegram user IDs the same elevated access (currently
// used to gate /stats) without hardcoding more IDs into the env vars.
func (kb *KavyaBot) registerSudo() {
	kb.teleBot.Handle("/sudo", func(c tele.Context) error {
		if c.Sender() == nil || c.Sender().ID != kb.cfg.OwnerID {
			return c.Send("sirf owner hi sudo manage kr skta h 🙅")
		}
		args := c.Args()
		if len(args) < 1 {
			return c.Send("aise likho:\n/sudo add <user_id>\n/sudo remove <user_id>\n/sudo list")
		}

		switch strings.ToLower(args[0]) {
		case "add":
			if len(args) < 2 {
				return c.Send("user id bhi do: /sudo add 123456789")
			}
			id, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return c.Send("ye valid user id nahi lag rahi")
			}
			kb.addSudo(id)
			return c.Send(fmt.Sprintf("✅ %d ko sudo access de diya", id))

		case "remove", "del", "rm":
			if len(args) < 2 {
				return c.Send("user id bhi do: /sudo remove 123456789")
			}
			id, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return c.Send("ye valid user id nahi lag rahi")
			}
			kb.removeSudo(id)
			return c.Send(fmt.Sprintf("✅ %d ka sudo access hata diya", id))

		case "list":
			sudoMu.Lock()
			ids := make([]int64, 0, len(sudoIDs))
			for id := range sudoIDs {
				ids = append(ids, id)
			}
			sudoMu.Unlock()
			if len(ids) == 0 {
				return c.Send("koi sudo user nahi hai abhi (owner ke alawa)")
			}
			var sb strings.Builder
			sb.WriteString("sudo users:\n")
			for _, id := range ids {
				sb.WriteString(fmt.Sprintf("- %d\n", id))
			}
			return c.Send(sb.String())

		default:
			return c.Send("aise likho:\n/sudo add <user_id>\n/sudo remove <user_id>\n/sudo list")
		}
	})
}
