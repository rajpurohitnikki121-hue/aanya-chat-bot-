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
	"regexp"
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
	aiClient.SetAnthropicFallback(cfg.AnthropicAPIKey, cfg.AnthropicModel)
	aiClient.SetCloudflareFallback(cfg.CloudflareAccountID, cfg.CloudflareAPIToken, cfg.CloudflareModel)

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

	var gamesStore *games.Store
	if cfg.MongoURI != "" {
		gamesStore, err = games.NewMongoStore(cfg.MongoURI, "kavya")
		if err != nil {
			return nil, fmt.Errorf("failed to initialize games mongo store: %w", err)
		}
		log.Println("Games store (coins/Wordle wins) using MongoDB — persists across redeploys")
	} else {
		gamesStore, err = games.NewStore("data/games.db")
		if err != nil {
			return nil, fmt.Errorf("failed to initialize games store: %w", err)
		}
		log.Println("Games store (coins/Wordle wins) using local SQLite — resets on redeploy without MONGO_URI")
	}

	kb := &KavyaBot{
		teleBot:    b,
		cfg:        cfg,
		aiClient:   aiClient,
		store:      store,
		gamesStore: gamesStore,
	}

	burstSec := cfg.BurstDelaySec
	if burstSec <= 0 || burstSec > 0.6 {
		burstSec = 0.35
	}
	kb.burst = NewBurstManager(burstSec, kb.handleAggregatedMessage)

	kb.teleBot.Use(kb.groupGuard)
	kb.loadUsers()
	kb.loadSudo()
	kb.teleBot.Use(kb.trackUser)
	kb.teleBot.Use(kb.afkGuard)
	kb.registerHandlers()
	kb.registerUserCommands()
	kb.registerSudo()
	kb.registerFun()
	kb.registerGroupFeatures()
	games.RegisterTruthOrDare(kb.teleBot, kb.gamesStore)
	games.RegisterQuiz(kb.teleBot, kb.gamesStore)
	games.RegisterTicTacToe(kb.teleBot, kb.gamesStore)
	games.RegisterWordle(kb.teleBot, kb.gamesStore)
	games.RegisterSnake(kb.teleBot, kb.gamesStore)
	return kb, nil
}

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
	if kb.teleBot.Me != nil && kb.teleBot.Me.Username != "" && strings.Contains(text, "@"+strings.ToLower(kb.teleBot.Me.Username)) {
		return true
	}
	name := strings.Fields(strings.ToLower(kb.cfg.BotName))
	if len(name) > 0 && name[0] != "" && strings.Contains(text, name[0]) {
		return true
	}
	if msg.ReplyTo != nil || strings.Contains(text, "@") || strings.HasPrefix(msg.Text, "/") {
		return false
	}
	for _, e := range msg.Entities {
		if e.Type == tele.EntityTMention {
			return false
		}
	}
	return msg.Text != ""
}

var kissRegex = regexp.MustCompile(`(?i)\bkiss\b|\bmuah+\b|\bkiss(es|ing)?\b|\bchumma\b|\bchu+mi\b`)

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

		if payload := strings.TrimSpace(c.Message().Payload); strings.HasPrefix(payload, "game_") {
			gameCmds := map[string]string{
				"game_wordle":    "/new",
				"game_snake":     "/snake",
				"game_truthdare": "/truthdare",
				"game_quiz":      "/quiz",
				"game_tictactoe": "/tictactoe",
				"game_besties":   "/besties",
			}
			if cmd, ok := gameCmds[payload]; ok {
				return c.Send(fmt.Sprintf("ayy ready to play? 🎮 type %s yaha to start!", cmd))
			}
		}

		userName := c.Sender().FirstName
		if userName == "" {
			userName = "friend"
		}
		greeting := fmt.Sprintf("hey %s what's up", ai.SanitizeText(userName))
		_ = kb.store.SaveMessage(c.Chat().ID, "assistant", greeting)
		return c.Send(greeting)
	})

	bestiesHandler := func(c tele.Context) (err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("PANIC in /besties handler: %v", r)
				err = c.Send("besties load nahi hui, thodi der baad try karo")
			}
		}()

		scopeID := int64(0) // 0 = global (all chats, all-time) — the default
		title := "💖 *Ayra Besties — Globally (All Time)*\n\n"
		if c.Message() != nil && strings.Contains(strings.ToLower(c.Message().Payload), "here") {
			scopeID = c.Chat().ID
			title = "💖 *Ayra Besties — This Chat*\n\n"
		}
		list, gberr := kb.store.GetBesties(scopeID, 10)
		if gberr != nil {
			log.Printf("GetBesties error: %v", gberr)
			return c.Send("besties load nahi hui, thodi der baad try karo")
		}
		if len(list) == 0 {
			return c.Send("Abhi tak kisi ki bestie stats nahi bani — roz baatein karo!")
		}
		var sb strings.Builder
		sb.WriteString(title)
		for i, b := range list {
			name := b.UserName
			if name == "" {
				name = fmt.Sprintf("User %d", b.UserID)
			}
			sb.WriteString(fmt.Sprintf("%d. *%s* — %d chats | %d pts ✨\n", i+1, name, b.TotalChats, b.Points))
		}
		sb.WriteString("\n_Is chat ka alag se dekhna ho to: /besties here_")
		return c.Send(sb.String(), tele.ModeMarkdown)
	}
	kb.teleBot.Handle("/besties", bestiesHandler)
	kb.teleBot.Handle("/bestie", bestiesHandler)

	kb.teleBot.Handle("/coins", func(c tele.Context) error {
		balance, err := kb.gamesStore.GetBalance(c.Chat().ID, c.Sender().ID)
		if err != nil {
			return c.Send("coins check nahi kar payi abhi, thodi der baad try karo")
		}
		return c.Send(fmt.Sprintf("🪙 Tumhare paas %d coins hain", balance))
	})

	kb.teleBot.Handle("/leaderboard", func(c tele.Context) (err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("PANIC in /leaderboard handler: %v", r)
				err = c.Send("leaderboard load nahi hui, thodi der baad try karo")
			}
		}()

		scopeID := int64(0) // 0 = global (all chats, all-time) — the default
		heading := "🏆 Leaderboard — Globally (All Time):\n"
		if c.Message() != nil && strings.Contains(strings.ToLower(c.Message().Payload), "here") {
			scopeID = c.Chat().ID
			heading = "🏆 Leaderboard — This Chat:\n"
		}
		entries, lberr := kb.gamesStore.Leaderboard(scopeID, 10)
		if lberr != nil {
			log.Printf("Leaderboard error: %v", lberr)
			return c.Send("leaderboard load nahi hui, thodi der baad try karo")
		}
		if len(entries) == 0 {
			return c.Send("Abhi tak koi coins nahi kamaya — games khelo! /truthdare /quiz /tictactoe /snake")
		}
		text := heading
		for i, e := range entries {
			text += fmt.Sprintf("%d. %s — %d 🪙\n", i+1, e.FirstName, e.Balance)
		}
		text += "\nIs chat ka alag se dekhna ho to: /leaderboard here"
		return c.Send(text)
	})

	kb.teleBot.Handle(tele.OnQuery, func(c tele.Context) error {
		botUser := ""
		if kb.teleBot.Me != nil {
			botUser = kb.teleBot.Me.Username
		}
		type gameEntry struct {
			title, desc, payload string
		}
		entries := []gameEntry{
			{"🔤 Wordle", "Guess the hidden word — /new, /new4, /new5, /new6", "game_wordle"},
			{"🐍 Snake & Ladder", "Classic board game with friends", "game_snake"},
			{"❓ Truth or Dare", "Play Truth or Dare with Ayra too", "game_truthdare"},
			{"🧠 Quiz", "Trivia questions, test your knowledge", "game_quiz"},
			{"⭕ Tic-Tac-Toe", "Classic 1v1 Tic-Tac-Toe", "game_tictactoe"},
			{"💖 Ayra Besties", "See who talks to Ayra the most", "game_besties"},
		}
		results := make(tele.Results, 0, len(entries))
		for i, e := range entries {
			r := &tele.ArticleResult{
				Title:       e.title,
				Description: e.desc,
				Text:        fmt.Sprintf("%s\n\n👇 Tap below to play with Ayra", e.title),
			}
			if botUser != "" {
				r.ReplyMarkup = &tele.ReplyMarkup{InlineKeyboard: [][]tele.InlineButton{
					{{Text: "▶️ Play " + e.title, URL: fmt.Sprintf("https://t.me/%s?start=%s", botUser, e.payload)}},
				}}
			}
			r.SetResultID(fmt.Sprintf("game_%d", i))
			results = append(results, r)
		}
		return c.Answer(&tele.QueryResponse{Results: results, CacheTime: 30})
	})

	kb.teleBot.Handle("/games", func(c tele.Context) error {
		return c.Send("Available games:\n/snake — Snake & Ladder (2+ players)\n/truthdare — Truth or Dare\n/quiz — Quiz/Trivia\n/tictactoe — Tic-Tac-Toe (1v1)\n/new, /new4, /new5, /new6 — Wordle (4/5/6 letter word guess)\n/wordleboard, /wordlescore — Wordle leaderboard\n/nickname — set/view your nickname\n/besties — Ayra Bestie List\n/coins — your balance\n/leaderboard — top coin earners")
	})

	kb.teleBot.Handle("/reset", func(c tele.Context) error {
		_ = kb.store.ClearHistory(c.Chat().ID)
		return c.Send("history wiped let's start fresh")
	})

	kb.teleBot.Handle("/ping", func(c tele.Context) error {
		return c.Send(fmt.Sprintf("%s is online and running smooth", kb.cfg.BotName))
	})

	kb.teleBot.Handle(tele.OnText, func(c tele.Context) error {
		if games.TryHandleWordleGuess(c) {
			return nil
		}
		if !kb.addressed(c) {
			return nil
		}
		if kissRegex.MatchString(c.Text()) {
			if fileID := stickers.GetStickerForCategory("kiss"); fileID != "" {
				return c.Reply(&tele.Sticker{File: tele.File{FileID: fileID}})
			}
		}
		senderName := displaySenderName(c)
		kb.burst.AddMessage(c, fmt.Sprintf("[%s]: %s", senderName, c.Text()))
		return nil
	})

	kb.teleBot.Handle(tele.OnSticker, func(c tele.Context) error {
		if !kb.addressed(c) {
			return nil
		}
		stk := c.Message().Sticker
		senderName := displaySenderName(c)
		if stk != nil {
			info := "[user sent a sticker"
			if stk.Emoji != "" {
				info += fmt.Sprintf(" with emoji %s", stk.Emoji)
			}
			if stk.SetName != "" {
				info += fmt.Sprintf(" from pack %s", stk.SetName)
			}
			info += "]"
			kb.burst.AddMessage(c, fmt.Sprintf("[%s]: %s", senderName, info))
		}
		cats := []string{"love", "laughing", "playful", "cool", "blushing", "greeting", "cry", "agreement", "sassy", "celebrate", "shocked", "neutral", "thinking", "confused", "dismiss"}
		reply := &tele.Sticker{File: tele.File{FileID: stickers.GetStickerForCategory(cats[rand.Intn(len(cats))])}}
		if reply.FileID == "" && stk != nil {
			reply.File = stk.File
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

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		visionDesc, err := kb.aiClient.DescribeImage(ctx, photoBytes)
		if err != nil {
			log.Printf("Vision description error: %v", err)
			visionDesc = "an image"
		}

		senderName := displaySenderName(c)
		caption := c.Message().Caption
		var userPrompt string
		if caption != "" {
			userPrompt = fmt.Sprintf("[%s]: [sent a photo showing: %s with caption: '%s']", senderName, visionDesc, caption)
		} else {
			userPrompt = fmt.Sprintf("[%s]: [sent a photo showing: %s]", senderName, visionDesc)
		}

		kb.burst.AddMessage(c, userPrompt)
		return nil
	})

	kb.teleBot.Handle(tele.OnAnimation, func(c tele.Context) error {
		if !kb.addressed(c) {
			return nil
		}
		senderName := displaySenderName(c)
		anim := c.Message().Animation
		if anim != nil && anim.Thumbnail != nil {
			if rc, err := kb.teleBot.File(&anim.Thumbnail.File); err == nil {
				thumbBytes, readErr := io.ReadAll(rc)
				rc.Close()
				if readErr == nil && len(thumbBytes) > 0 {
					ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
					desc, err := kb.aiClient.DescribeImage(ctx, thumbBytes)
					cancel()
					if err == nil && strings.TrimSpace(desc) != "" {
						kb.burst.AddMessage(c, fmt.Sprintf("[%s]: [sent a GIF showing: %s]", senderName, desc))
						return nil
					}
				}
			}
		}
		kb.burst.AddMessage(c, fmt.Sprintf("[%s]: [sent a GIF/animation]", senderName))
		return nil
	})

	kb.teleBot.Handle(tele.OnVoice, func(c tele.Context) error {
		if !kb.addressed(c) {
			return nil
		}
		voice := c.Message().Voice
		senderName := displaySenderName(c)
		if voice == nil {
			kb.burst.AddMessage(c, fmt.Sprintf("[%s]: [sent a voice note]", senderName))
			return nil
		}

		_ = c.Notify(tele.Typing)
		fileRC, err := kb.teleBot.File(&voice.File)
		if err != nil {
			log.Printf("Error downloading voice note: %v", err)
			kb.burst.AddMessage(c, fmt.Sprintf("[%s]: [sent a voice note that couldn't be opened]", senderName))
			return nil
		}
		defer fileRC.Close()

		audioBytes, err := io.ReadAll(fileRC)
		if err != nil {
			log.Printf("Error reading voice bytes: %v", err)
			kb.burst.AddMessage(c, fmt.Sprintf("[%s]: [sent a voice note that couldn't be read]", senderName))
			return nil
		}

		text, err := ai.TranscribeAudio(kb.cfg.GroqAPIKey, audioBytes, "voice.ogg")
		if err != nil || strings.TrimSpace(text) == "" {
			log.Printf("Voice transcription error: %v", err)
			kb.burst.AddMessage(c, fmt.Sprintf("[%s]: [sent a voice note that couldn't be understood]", senderName))
			return nil
		}

		kb.burst.AddMessage(c, fmt.Sprintf("[%s] (said via voice note): %s", senderName, text))
		return nil
	})

	kb.teleBot.Handle(tele.OnVideo, func(c tele.Context) error {
		if !kb.addressed(c) {
			return nil
		}
		kb.burst.AddMessage(c, fmt.Sprintf("[%s]: [sent a video]", displaySenderName(c)))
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
		kb.burst.AddMessage(c, fmt.Sprintf("[%s]: [sent a document: %s]", displaySenderName(c), fileName))
		return nil
	})
}

func displaySenderName(c tele.Context) string {
	if c == nil || c.Sender() == nil {
		return "User"
	}
	if strings.TrimSpace(c.Sender().FirstName) != "" {
		return strings.TrimSpace(c.Sender().FirstName)
	}
	if strings.TrimSpace(c.Sender().Username) != "" {
		return strings.TrimSpace(c.Sender().Username)
	}
	return fmt.Sprintf("User%d", c.Sender().ID)
}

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
	if c == nil || c.Chat() == nil || c.Sender() == nil {
		return
	}
	chatID := c.Chat().ID
	msgID := c.Message().ID
	userID := c.Sender().ID
	userName := displaySenderName(c)

	_ = c.Notify(tele.Typing)

	typingDuration := time.Duration(kb.cfg.TypingDelaySec * float64(time.Second))
	if typingDuration > 400*time.Millisecond {
		typingDuration = 250 * time.Millisecond
	}
	if typingDuration > 0 {
		time.Sleep(typingDuration)
	}

	stats, _ := kb.store.RecordUserChat(chatID, userID, userName, 2)
	_ = kb.store.SaveMessage(chatID, "user", aggregatedText)
	ai.RecordStyleSample(c.Sender().Username, aggregatedText)

	if greetings[plain(aggregatedText)] {
		line := greetReplies[rand.Intn(len(greetReplies))]
		_ = kb.store.SaveMessage(chatID, "assistant", line)
		if err := c.Reply(line); err != nil {
			log.Printf("Error sending greeting: %v", err)
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
	defer cancel()

	systemPrompt := ai.BuildSystemPrompt(kb.cfg.BotName, userName) + userNote(userID) + ai.StyleReferenceBlock()
	if stats != nil {
		systemPrompt += fmt.Sprintf("\nCurrent chatter stats for %s: total chats = %d, points = %d. If they chat regularly, keep their vibe warm and use cute nicknames naturally without any command.", userName, stats.TotalChats, stats.Points)
	}
	if c.Message().ReplyTo != nil && c.Message().ReplyTo.Sender != nil {
		repName := c.Message().ReplyTo.Sender.FirstName
		if repName == "" {
			repName = c.Message().ReplyTo.Sender.Username
		}
		if repName != "" {
			systemPrompt += fmt.Sprintf("\nNote: %s is replying to %s's message.", userName, repName)
		}
	}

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

	if aiResp.ReactionEmoji != "" && aiResp.ReactionEmoji != "no_reaction" && rand.Intn(5) == 0 {
		go kb.sendReaction(chatID, msgID, aiResp.ReactionEmoji)
	}

	if voiceRequestRegex.MatchString(aggregatedText) {
		go kb.sendVoiceReply(c, replyText)
	}
}

var voiceRequestRegex = regexp.MustCompile(`(?i)voice\s*(me|note|msg|message)?\s*(bol|bhej|sun|send)|awaaz\s*me|\bvn\s*(bhej|send)|bol\s*ke\s*(bata|suna)`)

// sendVoiceReply turns a reply into a spoken audio message (ElevenLabs
// preferred for the custom voice, Gemini TTS as a fallback) and sends it
// as an audio message alongside the text already sent.
func (kb *KavyaBot) sendVoiceReply(c tele.Context, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	var audioBytes []byte
	var err error
	if kb.cfg.ElevenLabsAPIKey != "" && kb.cfg.ElevenLabsVoiceID != "" {
		audioBytes, err = ai.GenerateElevenLabsTTS(ctx, kb.cfg.ElevenLabsAPIKey, kb.cfg.ElevenLabsVoiceID, text)
	}
	if (err != nil || len(audioBytes) == 0) && kb.cfg.GeminiAPIKey != "" {
		if gemErr := func() error {
			var e error
			audioBytes, e = ai.GenerateTTS(ctx, strings.Split(kb.cfg.GeminiAPIKey, ",")[0], text)
			return e
		}(); gemErr != nil {
			log.Printf("Voice reply TTS error: %v", gemErr)
			return
		}
	}
	if len(audioBytes) == 0 {
		return
	}

	audio := &tele.Audio{File: tele.FromReader(bytes.NewReader(audioBytes))}
	if err := c.Reply(audio); err != nil {
		log.Printf("Error sending voice reply: %v", err)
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
