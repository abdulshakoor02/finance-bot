package main

import (
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/abdulshakoor/finance-bot/ai"
	"github.com/abdulshakoor/finance-bot/bot"
	"github.com/abdulshakoor/finance-bot/config"
	"github.com/abdulshakoor/finance-bot/database"
	"github.com/abdulshakoor/finance-bot/logger"

	"github.com/joho/godotenv"
)

func main() {
	// Load .env file
	if err := godotenv.Load(); err != nil {
		fmt.Println("Warning: .env file not found, using environment variables")
	}

	// Initialize logger (must be done early)
	logDir := getEnv("LOG_DIR", "logs")
	logLevel := getEnv("LOG_LEVEL", "INFO")
	if err := logger.Init(logDir, logLevel); err != nil {
		fmt.Printf("Failed to initialize logger: %v\n", err)
	}
	defer logger.Close()

	log := logger.Get()
	log.Info("Starting Finance Bot",
		slog.String("log_level", logLevel),
		slog.String("log_dir", logDir),
	)

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		log.Error("Failed to load configuration", slog.String("error", err.Error()))
		fmt.Printf("Failed to load configuration: %v\n", err)
		os.Exit(1)
	}
	log.Info("Configuration loaded",
		slog.String("llm_model", cfg.LLMModel),
		slog.String("llm_url", cfg.LLMURL),
		slog.String("llm_api_key", logger.MaskToken(cfg.LLMAPIKey)),
		slog.String("mongo_database", cfg.MongoDatabase),
		slog.String("telegram_token", logger.MaskToken(cfg.TelegramBotToken)),
	)

	// Connect to MongoDB
	log.Info("Connecting to MongoDB",
		slog.String("mongo_uri", logger.MaskToken(cfg.MongoURI)),
	)
	db, err := database.New(cfg.MongoURI, cfg.MongoDatabase)
	if err != nil {
		log.Error("Failed to connect to database", slog.String("error", err.Error()))
		fmt.Printf("Failed to connect to database: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()
	log.Info("Connected to MongoDB successfully")

	// Create AI agent with tool calling
	log.Info("Initializing AI agent",
		slog.String("model", cfg.LLMModel),
	)
	agent := ai.NewAgent(cfg, db)
	log.Info("AI agent initialized")

	// Create Telegram bot
	log.Info("Initializing Telegram bot")
	telegramBot, err := bot.New(cfg.TelegramBotToken, db, agent)
	if err != nil {
		log.Error("Failed to create bot", slog.String("error", err.Error()))
		fmt.Printf("Failed to create bot: %v\n", err)
		os.Exit(1)
	}
	log.Info("Telegram bot initialized")

	// Handle graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	// Start bot in a goroutine
	go func() {
		log.Info("Starting bot polling loop")
		telegramBot.Start()
	}()

	log.Info("Bot is running! Press Ctrl+C to stop.")

	// Wait for shutdown signal
	sig := <-quit
	log.Info("Received shutdown signal", slog.String("signal", sig.String()))

	log.Info("Shutting down bot...")
	telegramBot.Stop()
	log.Info("Bot stopped. Goodbye!")
}

func getEnv(key, defaultValue string) string {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	return value
}
