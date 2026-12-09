package main

import (
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"kavya/bot"
	"kavya/config"
)

func main() {
	log.Println("Initializing bot...")

	cfg := config.LoadConfig()

	if cfg.BotToken == "" {
		log.Fatal("FATAL: BOT_TOKEN is required in .env or environment")
	}

	if cfg.GroqAPIKey == "" {
		log.Fatal("FATAL: GROQ_API_KEY is required in .env or environment")
	}

	b, err := bot.NewKavyaBot(cfg)
	if err != nil {
		log.Fatalf("FATAL: Failed to initialize bot: %v", err)
	}

	// Render's "Web Service" type expects the process to bind to $PORT and
	// answer HTTP requests — a Telegram long-polling bot normally never
	// listens on any port, so without this Render keeps reporting
	// "No open ports detected" and will eventually recycle the deploy.
	// This tiny server just answers "ok" to health checks; it doesn't
	// affect the bot's actual Telegram traffic at all.
	//
	// If you'd rather not run this, deploy the service as a Render
	// "Background Worker" instead of "Web Service" — workers don't require
	// an open port, and you can then remove this block.
	startHealthServer()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		<-sigChan
		log.Println("Received termination signal, shutting down bot...")
		_ = b.Close()
		os.Exit(0)
	}()

	b.Start()
}

func startHealthServer() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "10000" // Render's default if $PORT isn't set for some reason
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	go func() {
		log.Printf("Health check server listening on :%s", port)
		if err := http.ListenAndServe(":"+port, mux); err != nil {
			log.Printf("Health server error (bot keeps running regardless): %v", err)
		}
	}()
}
