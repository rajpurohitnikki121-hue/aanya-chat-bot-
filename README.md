🌸 Pixiiela's Companion Bot

A high-performance, ultra-lightweight Telegram bot engineered in Go (Golang) with telebot.v3, the Groq API for AI replies, ElevenLabs for voice notes, and MongoDB/SQLite for persistent storage.

Built for @pixiiela — a warm, witty, emotionally present Gen Z persona that keeps the group lively: welcomes in character, chats naturally in DM and group, and comes with built-in games.

⚡ Key Highlights Standalone Go Binary — single compiled binary, low memory footprint, fast startup. AI Engine (Groq) — fast responses following structured persona instructions. Expressive Voice Notes (ElevenLabs) — natural-sounding voice replies, used sparingly. MongoDB Atlas / SQLite Persistence — chat history and game coins survive restarts. Auto-detected persona name — rename the bot in @BotFather and the AI picks up the new name automatically, no redeploy needed. Human Pacing & Burst Aggregator — natural typing delays, coalesces rapid messages into one reply. Stickers & Reactions — contextual Telegram reactions and categorized stickers. Built-in games — Truth or Dare, Quiz/Trivia, Tic-Tac-Toe — all with a shared coin economy and leaderboard. Honesty by design

The persona is written so that if someone sincerely and directly asks whether it's a bot/AI, it says so — playfully, without breaking the vibe entirely, but it never insists on being a real human. It also never sends a generated image claiming to be a real photo of itself. If you modify ai/prompt.go, keep this — a bot built to persistently convince real people they're talking to an actual human isn't a good trust foundation for a community.

Project Structure . ├── ai/ │ ├── groq.go # Groq client (structured JSON schema calling & vision) │ ├── prompt.go # Persona & system instructions │ ├── sanitizer.go # Casual texting formatting │ └── tts.go # ElevenLabs and Gemini TTS generation ├── bot/ │ ├── bot.go # Telebot routing, chat actions, photo/voice/sticker handlers │ └── burst.go # Thread-safe message burst aggregator ├── config/ │ └── config.go # Configuration loader ├── db/ │ ├── store.go # Chat-history storage interface │ ├── mongo.go # MongoDB Atlas implementation │ └── sqlite.go # Local SQLite fallback ├── games/ │ ├── store.go # Coin economy (its own small SQLite file) │ ├── truthdare.go # /truthdare │ ├── quiz.go # /quiz │ ├── tictactoe.go # /tictactoe │ ├── wordle.go # /new /new4 /new5 /new6 /end /wordleboard /wordlescore │ └── wordle_words.go # Word lists (downloaded + cached, with a built-in fallback) ├── stickers/ │ └── stickers.go # Sticker catalog & category lookup ├── .env.example ├── Dockerfile ├── go.mod / go.sum └── main.go # Entrypoint + Render health-check server Commands Command What it does /start Greeting /reset Wipes this chat's AI memory /truthdare Start a Truth or Dare round /quiz Start a trivia question /tictactoe Start a 1v1 Tic-Tac-Toe game /new /new4 /new5 /new6 Start a Wordle game (default 5 letters) /end End the running Wordle in this chat /wordleboard [group|global] [today|week|month|year|all] [4|5|6] Wordle leaderboard /wordlescore [reply to a user] [same filters as above] One user's Wordle points/wins/rank /coins Check your coin balance /leaderboard Top coin earners in this chat /games List all games

Normal messages, stickers, photos, voice notes, and GIFs are all handled by the AI persona automatically — no command needed.

Quick Start 1. Requirements Go 1.24+ Telegram Bot Token (from @BotFather) Groq API Key (from console.groq.com) ElevenLabs API Key (optional — for voice notes) Gemini API Key (optional fallback for vision/TTS) MongoDB connection string (optional — falls back to local SQLite if left blank) 2. Configuration cp .env.example .env

Fill in your keys. OWNER_ID and CHANNEL_LINK are already filled in for you — not secrets, just identify you as the owner. Leave BOT_NAME blank; it's picked up automatically from your bot's Telegram profile.

Run Locally go run . 4. Build Standalone Binary go build -o bot . ./bot 5. Deploy 

Works with either Render service type:

Background Worker (recommended for a bot that only talks to Telegram, not the public web) — no port needed. Web Service — also works: main.go starts a tiny health-check HTTP server on $PORT automatically, so Render's "no open ports" check passes without this needing to be a real web app.

Set the same env vars from your .env in Render's dashboard (Environment tab) — don't commit your real .env file to the repo.

Notes This repo is a customized fork of an open-source Telegram companion-bot template, originally released under the GNU GPLv3. It stays GPLv3; if you ever distribute binaries or source from this repo publicly, keep it open under the same license. Game coins live in their own local SQLite file (data/games.db), separate from chat history — back both up if you care about progress/leaderboards surviving a redeploy with no persistent disk. Wordle guesses are plain group messages (no command), so in groups the bot needs either to be a group admin or have Privacy Mode turned off in @BotFather — otherwise Telegram won't deliver plain-text group messages to it at all.

