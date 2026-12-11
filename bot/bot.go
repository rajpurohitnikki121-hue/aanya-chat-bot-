package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"math/rand"
	"net/http"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"kavya/ai"
	"kavya/config"
	"kavya/db"
	"kavya/games"
	"kavya/stickers"
)

type KavyaBot struct {
	teleBot    *tele.Bot
	cfg        *config.Config
	aiClient   *ai.GroqClient
	store      db.Store
	gamesStore *games.Store
	burst      *BurstManager
}

func NewKavyaBot(cfg *config.Config) (*KavyaBot, error) {
	pref := tele.Settings{
		Token:  cfg.BotToken,
		Poller: &tele.LongPoller{Timeout: 10 * time.Second},
	}

	b, err := tele.NewBot(pref)
	if err != nil {
		return nil, fmt.Errorf("telebot init error: %w", err)
	}

	// Auto-detect the persona's name from the bot's actual Telegram profile
	// (whatever you named it in @BotFather) unless BOT_NAME was explicitly
	// set in .env to override it. This way renaming the bot on Telegram is
	// enough — no code/env change needed for the AI to pick up the new name.
	if cfg.BotName == "" && b.Me != nil {
		if b.Me.FirstName != "" {
			cfg.BotName = b.Me.FirstName
		} else if b.Me.Username != "" {
			cfg.BotName = b.Me.Username
		}
	}
	log.Printf("Persona name resolved to: %s", cfg.BotName)

	aiClient := ai.NewGroqClient(cfg.GroqAPIKey, cfg.GroqModel, cfg.GroqVisionModel)
	aiClient.SetGeminiFallback(cfg.GeminiAPIKey, cfg.GeminiModel)

	var store db.Store
	if cfg.MongoURI != "" {
		log.Println("Connecting to MongoDB Atlas...")
		mongoStore, err := db.NewMongoStore(cfg.MongoURI, "kavya")
		if err != nil {
			return nil, fmt.Errorf("failed to connect to mongodb: %w", err)
		}
		log.Println("Successfully connected to MongoDB (database: kavya)")
		store = mongoStore
	} else {
		log.Printf("No MONGO_URI provided, falling back to SQLite (%s)...", cfg.SQLitePath)
		sqliteStore, err := db.NewSQLiteStore(cfg.SQLitePath)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize sqlite store: %w", err)
		}
		store = sqliteStore
	}

	gamesStore, err := games.NewStore("data/games.db")
	if err != nil {
		return nil, fmt.Errorf("failed to initialize games store: %w", err)
	}

	kb := &KavyaBot{
		teleBot:    b,
		cfg:        cfg,
		aiClient:   aiClient,
		store:      store,
		gamesStore: gamesStore,
	}

	kb.burst = NewBurstManager(cfg.BurstDelaySec, kb.handleAggregatedMessage)
	kb.teleBot.Use(kb.groupGuard) // must come before the handlers
	kb.loadUsers()
	kb.teleBot.Use(kb.trackUser)
	kb.teleBot.Use(kb.afkGuard)
	kb.registerHandlers()
	kb.registerUserCommands()
	kb.registerFun()
	kb.registerGroupFeatures()
	games.RegisterTruthOrDare(kb.teleBot, kb.gamesStore)
	games.RegisterQuiz(kb.teleBot, kb.gamesStore)
	games.RegisterTicTacToe(kb.teleBot, kb.gamesStore)
	games.RegisterWordle(kb.teleBot, kb.gamesStore)
	return kb, nil
}

// addressed reports whether the bot should answer. In private chat always; in
// groups only when someone replies to it or says its name, which saves API calls.
func (kb *KavyaBot) addressed(c tele.Context) bool {
	msg := c.Message()
	if msg == nil || c.Sender() == nil || c.Sender().IsBot {
		return false
	}
	if msg.Chat.Type == tele.ChatPrivate {
		return true
	}
	if msg.ReplyTo != nil && msg.ReplyTo.Sender != nil && msg.ReplyTo.Sender.ID == kb.teleBot.Me.ID {
		return true
	}
	text := strings.ToLower(msg.Text + " " + msg.Caption)
	if strings.Contains(text, "@"+strings.ToLower(kb.teleBot.Me.Username)) {
		return true
	}
	name := strings.Fields(strings.ToLower(kb.cfg.BotName))
	if len(name) > 0 && strings.Contains(text, name[0]) {
		return true
	}
	// plain group messages: not a reply and nobody tagged
	if msg.ReplyTo != nil || strings.Contains(text, "@") || strings.HasPrefix(msg.Text, "/") {
		return false
	}
	for _, e := range msg.Entities {
		if e.Type == tele.EntityTMention {
			return false
		}
	}
	return msg.Text != "" || msg.Sticker != nil
}

var welcomeLines = []string{
	"%s Sawagat h ✨",
	"%s wlcm wlcm 🎉",
	"%s mere gc me wlcm h apka 🌸",
	"huiii %s sawagat h 👀",
	"wlcm wlcm %s 🌸 kaise ho",
	"%s aagye aap wlcm h ✨",
	"huui %s wlcm khana khai? 👀",
	"%s wlcm gc me msttt raho 🦋",
	"arre %s aao aao sawagat h 🌺",
	"%s wlcm ji ab bhagna mat 😭",
	"hey %s wlcm intro do jldi 👀",
	"%s sawagat h apka, mst mst raho ✨",
}

func (kb *KavyaBot) registerHandlers() {
	kb.teleBot.Handle(tele.OnUserJoined, func(c tele.Context) error {
		u := c.Message().UserJoined
		if u == nil || u.IsBot {
			return nil
		}
		tag := fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, u.ID, html.EscapeString(u.FirstName))
		line := welcomeLines[rand.Intn(len(welcomeLines))]
		return c.Send(fmt.Sprintf(line, tag), tele.ModeHTML)
	})

	kb.teleBot.Handle("/start", func(c tele.Context) error {
		go kb.logStart(c)
		_ = c.Notify(tele.Typing)
		time.Sleep(1 * time.Second)
		userName := c.Sender().FirstName
		if userName == "" {
			userName = "friend"
		}
		greeting := fmt.Sprintf("hey %s what's up", ai.SanitizeText(userName))
		_ = kb.store.SaveMessage(c.Chat().ID, "assistant", greeting)
		return c.Send(greeting)
	})

	kb.teleBot.Handle("/coins", func(c tele.Context) error {
		balance, err := kb.gamesStore.GetBalance(c.Chat().ID, c.Sender().ID)
		if err != nil {
			return c.Send("coins check nahi kar payi abhi, thodi der baad try karo")
		}
		return c.Send(fmt.Sprintf("🪙 Tumhare paas %d coins hain", balance))
	})

	kb.teleBot.Handle("/leaderboard", func(c tele.Context) error {
		entries, err := kb.gamesStore.Leaderboard(c.Chat().ID, 10)
		if err != nil || len(entries) == 0 {
			return c.Send("Abhi tak koi coins nahi kamaya — games khelo! /truthdare /quiz /tictactoe")
		}
		text := "🏆 Leaderboard:\n"
		for i, e := range entries {
			text += fmt.Sprintf("%d. %s — %d 🪙\n", i+1, e.FirstName, e.Balance)
		}
		return c.Send(text)
	})

	kb.teleBot.Handle("/games", func(c tele.Context) error {
		return c.Send("Available games:\n/truthdare — Truth or Dare\n/quiz — Quiz/Trivia\n/tictactoe — Tic-Tac-Toe (1v1)\n/new, /new4, /new5, /new6 — Wordle (word guess)\n/end — end the running Wordle\n/wordleboard, /wordlescore — Wordle leaderboard/score\n/coins — your balance\n/leaderboard — top coin earners")
	})

	kb.teleBot.Handle("/reset", func(c tele.Context) error {
		_ = kb.store.ClearHistory(c.Chat().ID)
		return c.Send("history wiped let's start fresh")
	})

	kb.teleBot.Handle("/ping", func(c tele.Context) error {
		return c.Send(fmt.Sprintf("%s is online and running smooth", kb.cfg.BotName))
	})

	kb.teleBot.Handle(tele.OnText, func(c tele.Context) error {
		// A plain word of the right length is checked against any Wordle
		// game running in this chat first — any member can guess, not just
		// whoever is "addressed", so this must run before that check.
		if games.TryHandleWordleGuess(c) {
			return nil
		}
		if !kb.addressed(c) {
			return nil
		}
		kb.burst.AddMessage(c, c.Text())
		return nil
	})

	kb.teleBot.Handle(tele.OnSticker, func(c tele.Context) error {
		if !kb.addressed(c) {
			return nil
		}
		cats := []string{"love", "laughing", "playful", "cool", "blushing", "greeting"}
		reply := &tele.Sticker{File: tele.File{FileID: stickers.GetStickerForCategory(cats[rand.Intn(len(cats))])}}
		if reply.FileID == "" {
			reply.File = c.Message().Sticker.File // send the same one back
		}
		return c.Reply(reply)
	})

	kb.teleBot.Handle(tele.OnPhoto, func(c tele.Context) error {
		if !kb.addressed(c) {
			return nil
		}
		photo := c.Message().Photo
		if photo == nil {
			return nil
		}

		_ = c.Notify(tele.Typing)
		fileRC, err := kb.teleBot.File(&photo.File)
		if err != nil {
			log.Printf("Error downloading photo: %v", err)
			return c.Reply("couldn't open that photo for some reason")
		}
		defer fileRC.Close()

		photoBytes, err := io.ReadAll(fileRC)
		if err != nil {
			log.Printf("Error reading photo bytes: %v", err)
			return c.Reply("couldn't read that photo")
		}

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		visionDesc, err := kb.aiClient.DescribeImage(ctx, photoBytes)
		if err != nil {
			log.Printf("Vision description error: %v", err)
			visionDesc = "an image"
		}

		caption := c.Message().Caption
		var userPrompt string
		if caption != "" {
			userPrompt = fmt.Sprintf("[user sent a photo showing: %s with caption: '%s']", visionDesc, caption)
		} else {
			userPrompt = fmt.Sprintf("[user sent a photo showing: %s]", visionDesc)
		}

		kb.burst.AddMessage(c, userPrompt)
		return nil
	})

	kb.teleBot.Handle(tele.OnAnimation, func(c tele.Context) error {
		if !kb.addressed(c) {
			return nil
		}
		kb.burst.AddMessage(c, "[user sent a GIF/animation]")
		return nil
	})

	kb.teleBot.Handle(tele.OnVoice, func(c tele.Context) error {
		if !kb.addressed(c) {
			return nil
		}
		kb.burst.AddMessage(c, "[user sent a voice note]")
		return nil
	})

	kb.teleBot.Handle(tele.OnVideo, func(c tele.Context) error {
		if !kb.addressed(c) {
			return nil
		}
		kb.burst.AddMessage(c, "[user sent a video]")
		return nil
	})

	kb.teleBot.Handle(tele.OnDocument, func(c tele.Context) error {
		if !kb.addressed(c) {
			return nil
		}
		doc := c.Message().Document
		fileName := "a document"
		if doc != nil && doc.FileName != "" {
			fileName = doc.FileName
		}
		kb.burst.AddMessage(c, fmt.Sprintf("[user sent a document: %s]", fileName))
		return nil
	})
}

// fallbackLines are shown only when the AI call itself fails (network error,
// or a Groq rate limit that survived the retries in ai/groq.go). Varied so a
// rough patch doesn't look like the bot repeating one dead line over and over.
var fallbackLines = []string{
	"ek sec ruk, mera dimag hang hogya 😭",
	"arre yrr signal udd gya mera bol fir se?",
	"wait wait net lag raha hai mera ek min",
	"uff abhi thoda lag hora hai sb hold on",
	"mera brain buffer kar raha hai rn 2 min do",
}

func randomFallbackLine() string {
	return fallbackLines[rand.Intn(len(fallbackLines))]
}

func (kb *KavyaBot) handleAggregatedMessage(c tele.Context, aggregatedText string) {
	chatID := c.Chat().ID
	msgID := c.Message().ID
	userName := c.Sender().FirstName
	if userName == "" {
		userName = c.Sender().Username
	}

	_ = c.Notify(tele.Typing)

	typingDuration := time.Duration(kb.cfg.TypingDelaySec * float64(time.Second))
	if typingDuration > 0 {
		time.Sleep(typingDuration)
	}

	_ = kb.store.SaveMessage(chatID, "user", aggregatedText)

	if greetings[plain(aggregatedText)] {
		line := greetReplies[rand.Intn(len(greetReplies))]
		_ = kb.store.SaveMessage(chatID, "assistant", line)
		if err := c.Reply(line); err != nil {
			log.Printf("Error sending greeting: %v", err)
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	systemPrompt := ai.BuildSystemPrompt(kb.cfg.BotName, userName) + userNote(c.Sender().ID)
	chatHist, err := kb.store.GetHistory(chatID, kb.cfg.HistoryLimit)
	if err != nil {
		log.Printf("Error retrieving chat history: %v", err)
	}

	aiResp, err := kb.aiClient.GenerateResponse(ctx, systemPrompt, chatHist)
	if err != nil {
		log.Printf("AI error for chat %d: %v", chatID, err)
		_ = c.Reply(randomFallbackLine())
		return
	}

	replyText := aiResp.ReplyText
	if replyText == "" || replyText == "no_output" {
		replyText = "hmm bolo na 👀"
	}

	_ = kb.store.SaveMessage(chatID, "assistant", replyText)
	if err := c.Reply(replyText); err != nil {
		log.Printf("Error sending text reply: %v", err)
	}

	// a reaction only now and then, and always along with the text
	if aiResp.ReactionEmoji != "" && aiResp.ReactionEmoji != "no_reaction" && rand.Intn(5) == 0 {
		go kb.sendReaction(chatID, msgID, aiResp.ReactionEmoji)
	}
}

func (kb *KavyaBot) sendReaction(chatID int64, messageID int, emoji string) {
	url := fmt.Sprintf("https://api.telegram.org/bot%s/setMessageReaction", kb.cfg.BotToken)
	payload := map[string]interface{}{
		"chat_id":    chatID,
		"message_id": messageID,
		"reaction": []map[string]string{
			{"type": "emoji", "emoji": emoji},
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return
	}

	req, err := http.NewRequest("POST", url, bytes.NewReader(bodyBytes))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
}

func (kb *KavyaBot) Close() error {
	_ = kb.gamesStore.Close()
	return kb.store.Close()
}

func (kb *KavyaBot) Start() {
	log.Printf("Starting %s Telegram bot (@%s)...", kb.cfg.BotName, kb.teleBot.Me.Username)
	kb.teleBot.Start()
}
