package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	tele "gopkg.in/telebot.v3"
)

type Profile struct {
	ID     int64    `bson:"_id" json:"id"`
	Name   string   `bson:"name" json:"name"`
	Nick   string   `bson:"nick" json:"nick"`
	Gender string   `bson:"gender" json:"gender"` // "male", "female", or ""
	Chats  int      `bson:"chats" json:"chats"`
	Likes  []string `bson:"likes" json:"likes"`
}

const usersFile = "data/users.json"

var (
	startedAt = time.Now()

	userMu   sync.Mutex
	profiles = map[int64]*Profile{}
	userColl *mongo.Collection

	likeRes = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:mujhe|muje|mujh ko|mko|mereko)\s+(.{2,30}?)\s+(?:bohot\s+|bahut\s+)?(?:pasand|psnd|pasnd|ach+h?a\s+(?:lagta|lgta)|ach+h?i\s+(?:lagti|lgti))`),
		regexp.MustCompile(`(?i)\bi\s+(?:really\s+)?(?:like|love)\s+([\p{L}\p{N} ]{2,30})`),
		regexp.MustCompile(`(?i)(?:my|meri|mera)\s+(?:fav|favourite|favorite)\s+([\p{L}\p{N} ]{2,25}?\s+(?:is|h|hai)\s+[\p{L}\p{N} ]{2,25})`),
	}
	notLikeRe = regexp.MustCompile(`(?i)\b(?:nhi|nahi|nahin|not|don'?t)\b`)
	nameRe    = regexp.MustCompile(`(?i)mera\s+(?:naam|nam)\s+([\p{L}]{2,20})\s+(?:h|hai|he)\b`)

	maleGrammarRe   = regexp.MustCompile(`(?i)\b(?:kar\s+raha|ja\s+raha|aa\s+raha|so\s+raha|kha\s+raha|gya|gaya|tha|karta\s+hu|samjha|dekha|bhai|bro|ladka)\b`)
	femaleGrammarRe = regexp.MustCompile(`(?i)\b(?:kar\s+rahi|ja\s+rahi|aa\s+rahi|so\s+rahi|kha\s+rahi|gyi|gayi|thi|karti\s+hu|krugi|karungi|bnugi|puchri|bhn|behen|didi|ladki)\b`)

	cuteNickPool    = []string{"cutie", "cutu", "pokie", "dudu", "babu", "babe", "puku", "darlu"}
	cuteMaleNicks   = cuteNickPool
	cuteFemaleNicks = cuteNickPool
	cuteNeutralNick = cuteNickPool
)

func (kb *KavyaBot) loadUsers() {
	if kb.cfg.MongoURI != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		client, err := mongo.Connect(ctx, options.Client().ApplyURI(kb.cfg.MongoURI))
		if err != nil {
			log.Printf("User store: mongo connect failed: %v", err)
			return
		}
		userColl = client.Database("kavya").Collection("users")
		cur, err := userColl.Find(ctx, bson.M{})
		if err != nil {
			log.Printf("User store: load failed: %v", err)
			return
		}
		var list []*Profile
		if err := cur.All(ctx, &list); err != nil {
			log.Printf("User store: read failed: %v", err)
		}
		for _, p := range list {
			profiles[p.ID] = p
		}
		return
	}
	if data, err := os.ReadFile(usersFile); err == nil {
		if err := json.Unmarshal(data, &profiles); err != nil {
			log.Printf("User store: bad %s: %v", usersFile, err)
		}
	}
}

func saveProfile(p *Profile) {
	if userColl != nil {
		doc := *p
		doc.Likes = append([]string{}, p.Likes...)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := userColl.ReplaceOne(ctx, bson.M{"_id": doc.ID}, doc, options.Replace().SetUpsert(true)); err != nil {
				log.Printf("User store: save failed: %v", err)
			}
		}()
		return
	}
	writeUsersFile()
}

func writeUsersFile() {
	if data, err := json.Marshal(profiles); err == nil {
		_ = os.WriteFile(usersFile, data, 0600)
	}
}

func profileOf(id int64, name string) (*Profile, bool) {
	p, ok := profiles[id]
	if !ok {
		p = &Profile{ID: id, Name: name}
		profiles[id] = p
	} else if name != "" && p.Name != name {
		p.Name = name
	}
	return p, !ok
}

func addLike(p *Profile, like string) {
	like = strings.Join(strings.Fields(like), " ")
	if r := []rune(like); len(r) > 30 {
		like = string(r[:30])
	}
	if like == "" {
		return
	}
	for _, l := range p.Likes {
		if strings.EqualFold(l, like) {
			return
		}
	}
	p.Likes = append(p.Likes, like)
	if len(p.Likes) > 6 {
		p.Likes = p.Likes[1:]
	}
}

func detectGenderFromText(text string) string {
	m := maleGrammarRe.MatchString(text)
	f := femaleGrammarRe.MatchString(text)
	if m && !f {
		return "male"
	}
	if f && !m {
		return "female"
	}
	return ""
}

func assignCuteNicknameIfRegular(p *Profile) {
	if p.Nick != "" || p.Chats < 5 {
		return
	}
	idx := int(p.ID)
	if idx < 0 {
		idx = -idx
	}
	switch p.Gender {
	case "male":
		p.Nick = cuteMaleNicks[idx%len(cuteMaleNicks)]
	case "female":
		p.Nick = cuteFemaleNicks[idx%len(cuteFemaleNicks)]
	default:
		p.Nick = cuteNeutralNick[idx%len(cuteNeutralNick)]
	}
}

func (kb *KavyaBot) trackUser(next tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		m := c.Message()
		if c.Callback() != nil || m == nil || m.Sender == nil || m.Sender.IsBot || m.UserJoined != nil {
			return next(c)
		}
		toBot := kb.addressed(c)

		userMu.Lock()
		if isGroup(m.Chat) {
			if g, isNew := profileOf(m.Chat.ID, m.Chat.Title); isNew {
				saveProfile(g)
			}
		}
		p, changed := profileOf(m.Sender.ID, m.Sender.FirstName)
		if toBot {
			p.Chats++
			changed = true

			if g := detectGenderFromText(m.Text); g != "" && p.Gender != g {
				p.Gender = g
				if p.Nick == "" && p.Chats >= 5 {
					assignCuteNicknameIfRegular(p)
				}
			} else if p.Nick == "" && p.Chats >= 5 {
				assignCuteNicknameIfRegular(p)
			}

			if x := nameRe.FindStringSubmatch(m.Text); x != nil {
				p.Nick, changed = x[1], true
			}
			if !notLikeRe.MatchString(m.Text) {
				for _, re := range likeRes {
					x := re.FindStringSubmatch(m.Text)
					if x == nil {
						continue
					}
					switch strings.ToLower(strings.TrimSpace(x[1])) {
					case "you", "u", "it", "this", "that", "tum", "ye", "wo":
						continue
					}
					addLike(p, x[1])
					changed = true
				}
			}
		}
		if changed {
			saveProfile(p)
		}
		userMu.Unlock()

		return next(c)
	}
}

func userNote(id int64) string {
	userMu.Lock()
	defer userMu.Unlock()
	p, ok := profiles[id]
	if !ok {
		return ""
	}
	note := ""
	if p.Gender != "" {
		note += fmt.Sprintf("\nDetected user gender from chat grammar: %s (match tone & grammar accurately)", p.Gender)
	} else {
		note += "\nUser gender is not yet clear from messages: keep tone/slang gender-neutral"
	}
	if p.Nick != "" {
		note += fmt.Sprintf("\nRegular/cute nickname for this user: %q (use naturally when fitting)", p.Nick)
	}
	if len(p.Likes) > 0 {
		note += fmt.Sprintf("\nRemembered details/likes of this user: %q (bring up naturally when relevant)", strings.Join(p.Likes, ", "))
	}
	return note
}

func forgetChat(id int64) {
	userMu.Lock()
	defer userMu.Unlock()
	delete(profiles, id)
	if userColl == nil {
		writeUsersFile()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = userColl.DeleteOne(ctx, bson.M{"_id": id})
}

func (kb *KavyaBot) registerUserCommands() {
	kb.registerBroadcast()

	kb.teleBot.Handle("/stats", func(c tele.Context) error {
		if c.Sender() == nil || !kb.isSudo(c.Sender().ID) {
			return c.Send("ye command sirf admin/owner ke liye h 🙅")
		}
		showNames := c.Chat().Type == tele.ChatPrivate && c.Sender().ID == kb.cfg.OwnerID

		userMu.Lock()
		users := 0
		var names []string
		for id, p := range profiles {
			if id > 0 {
				users++
			} else {
				names = append(names, p.Name)
			}
		}
		userMu.Unlock()

		groupMu.Lock()
		active, protected := 0, 0
		for _, g := range groups {
			if g.active {
				active++
			}
			if g.protect {
				protected++
			}
		}
		groupMu.Unlock()

		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)

		text := fmt.Sprintf("📊 %s stats\n\n👤 total users: %d\n👥 total gc: %d\n🔔 active on: %d\n🛡 protect on: %d\n⏱ uptime: %s\n💾 ram: %d MB",
			kb.cfg.BotName, users, len(names), active, protected,
			time.Since(startedAt).Round(time.Second), mem.Sys/1024/1024)

		if showNames && len(names) > 0 {
			sort.Strings(names)
			if len(names) > 50 {
				names = append(names[:50], "...")
			}
			text += "\n\ngc list:\n• " + strings.Join(names, "\n• ")
		}
		return c.Send(text)
	})

	kb.teleBot.Handle("/nickname", func(c tele.Context) error {
		arg := strings.TrimSpace(c.Message().Payload)
		userMu.Lock()
		defer userMu.Unlock()
		p, _ := profileOf(c.Sender().ID, c.Sender().FirstName)
		if arg == "" {
			if p.Nick == "" {
				return c.Reply("abhi tak koi nickname nahi h tumhara — set karne ke liye likho: /nickname <naam>")
			}
			return c.Reply(fmt.Sprintf("tumhara nickname: %q", p.Nick))
		}
		if r := []rune(arg); len(r) > 20 {
			arg = string(r[:20])
		}
		p.Nick = arg
		saveProfile(p)
		return c.Reply(fmt.Sprintf("thik h ab se tumhe %q bulaungi 💕", p.Nick))
	})

	kb.teleBot.Handle("/forget", func(c tele.Context) error {
		userMu.Lock()
		p, _ := profileOf(c.Sender().ID, c.Sender().FirstName)
		p.Nick, p.Gender, p.Likes = "", "", nil
		saveProfile(p)
		userMu.Unlock()
		return c.Reply("thik h sb bhul gyi")
	})
}
