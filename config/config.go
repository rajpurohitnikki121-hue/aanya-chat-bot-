package config

import (
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	// Essential credentials (from .env or environment)
	BotToken          string
	GroqAPIKey        string
	GeminiAPIKey      string
	AnthropicAPIKey   string
	ElevenLabsAPIKey  string
	ElevenLabsVoiceID string
	MongoURI          string

	// 3rd-line text fallback, tried when Groq and Gemini fail.
	// Cloudflare Workers AI (api.cloudflare.com).
	CloudflareAccountID string
	CloudflareAPIToken  string

	// Persona settings
	BotName string

	// Owner / community info (used in credits, admin-only commands, etc.)
	OwnerID     int64
	ChannelLink string

	// AI models (sensibly defaulted in code)
	GroqModel       string
	GroqVisionModel string
	GeminiModel     string
	AnthropicModel  string
	CloudflareModel string

	// Pacing & context limits (sensibly defaulted in code)
	BurstDelaySec  float64
	TypingDelaySec float64
	HistoryLimit   int

	// Database fallback (if MongoURI is empty)
	SQLitePath string
}

func LoadConfig() *Config {
	if err := godotenv.Load(); err != nil {
		log.Println("Note: .env file not found or reading from environment")
	}

	botToken := os.Getenv("BOT_TOKEN")
	groqKey := os.Getenv("GROQ_API_KEY")
	geminiKey := os.Getenv("GEMINI_API_KEY")
	anthropicKey := os.Getenv("ANTHROPIC_API_KEY")
	elevenKey := os.Getenv("ELEVENLABS_API_KEY")
	elevenVoice := os.Getenv("ELEVENLABS_VOICE_ID")
	if elevenVoice == "" {
		elevenVoice = "21m00Tcm4TlvDq8ikWAM"
	}
	mongoURI := os.Getenv("MONGO_URI")

	botName := os.Getenv("BOT_NAME")

	var ownerID int64
	if v := os.Getenv("OWNER_ID"); v != "" {
		if parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			ownerID = parsed
		} else {
			log.Printf("Warning: OWNER_ID %q is not a valid number, ignoring", v)
		}
	}
	channelLink := strings.TrimSpace(os.Getenv("CHANNEL_LINK"))

	groqModel := os.Getenv("GROQ_MODEL")
	if groqModel == "" {
		groqModel = "qwen/qwen3.8-27b"
	}

	groqVisionModel := os.Getenv("GROQ_VISION_MODEL")
	if groqVisionModel == "" {
		groqVisionModel = "qwen/qwen3.8-27b"
	}

	geminiModel := os.Getenv("GEMINI_MODEL")
	if geminiModel == "" {
		geminiModel = "gemini-3.5-flash-lite"
	}

	anthropicModel := os.Getenv("ANTHROPIC_MODEL")
	if anthropicModel == "" {
		anthropicModel = "claude-3-5-haiku-latest"
	}

	cfAccountID := strings.TrimSpace(os.Getenv("CLOUDFLARE_ACCOUNT_ID"))
	cfAPIToken := strings.TrimSpace(os.Getenv("CLOUDFLARE_API_TOKEN"))
	cfModel := os.Getenv("CLOUDFLARE_MODEL")
	if cfModel == "" {
		cfModel = "@cf/meta/llama-3.1-8b-instruct"
	}

	return &Config{
		BotToken:            botToken,
		GroqAPIKey:          groqKey,
		GeminiAPIKey:        geminiKey,
		AnthropicAPIKey:     anthropicKey,
		ElevenLabsAPIKey:    elevenKey,
		ElevenLabsVoiceID:   elevenVoice,
		MongoURI:            strings.TrimSpace(mongoURI),
		BotName:             botName,
		OwnerID:             ownerID,
		ChannelLink:         channelLink,
		GroqModel:           groqModel,
		GroqVisionModel:     groqVisionModel,
		GeminiModel:         geminiModel,
		AnthropicModel:      anthropicModel,
		CloudflareAccountID: cfAccountID,
		CloudflareAPIToken:  cfAPIToken,
		CloudflareModel:     cfModel,
		BurstDelaySec:       1.0,
		TypingDelaySec:      0.4,
		HistoryLimit:        8,
		SQLitePath:          "data/kavya.db",
	}
}
