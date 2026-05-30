package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"

	"github.com/abdulshakoor/finance-bot/logger"
)

// Config holds all configuration for the application
type Config struct {
	// Telegram Bot
	TelegramBotToken string

	// MongoDB
	MongoURI      string
	MongoDatabase string

	// AI/LLM
	LLMURL    string
	LLMModel  string
	LLMAPIKey string

	// Logging
	LogDir  string
	LogLevel string
}

// Load reads configuration from environment variables
func Load() (*Config, error) {
	log := logger.WithComponent("config")

	cfg := &Config{
		// Telegram Bot
		TelegramBotToken: getEnv("TELEGRAM_BOT_TOKEN", ""),

		// MongoDB
		MongoURI:      getEnv("MONGO_URI", "mongodb://localhost:27017"),
		MongoDatabase: getEnv("MONGO_DATABASE", "finance_bot"),

		// AI/LLM
		LLMURL:    getEnv("LLM_URL", "https://api.openai.com/v1"),
		LLMModel:  getEnv("LLM_MODEL", "gpt-4o-mini"),
		LLMAPIKey: getEnv("LLM_API_KEY", ""),

		// Logging
		LogDir:   getEnv("LOG_DIR", "logs"),
		LogLevel: getEnv("LOG_LEVEL", "INFO"),
	}

	log.Info("Configuration loaded from environment",
		slog.String("llm_model", cfg.LLMModel),
		slog.String("llm_url", cfg.LLMURL),
		slog.String("llm_api_key_masked", logger.MaskToken(cfg.LLMAPIKey)),
		slog.String("mongo_database", cfg.MongoDatabase),
		slog.String("mongo_uri_masked", logger.MaskToken(cfg.MongoURI)),
		slog.String("telegram_token_masked", logger.MaskToken(cfg.TelegramBotToken)),
		slog.String("log_dir", cfg.LogDir),
		slog.String("log_level", cfg.LogLevel),
	)

	// Validate required fields
	if cfg.TelegramBotToken == "" {
		log.Error("Missing required configuration", slog.String("field", "TELEGRAM_BOT_TOKEN"))
		return nil, fmt.Errorf("TELEGRAM_BOT_TOKEN is required")
	}
	if cfg.LLMAPIKey == "" {
		log.Error("Missing required configuration", slog.String("field", "LLM_API_KEY"))
		return nil, fmt.Errorf("LLM_API_KEY is required")
	}

	log.Info("Configuration validated successfully")
	return cfg, nil
}

// getEnv retrieves an environment variable or returns a default value
func getEnv(key, defaultValue string) string {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	// Log env var access (without value for sensitive keys)
	isSensitive := keyContains(key, "TOKEN", "KEY", "PASSWORD", "SECRET")
	if isSensitive {
		logger.Get().Debug("Environment variable loaded (sensitive)",
			slog.String("env_var", key),
			slog.String("value_masked", logger.MaskToken(value)),
		)
	} else {
		logger.Get().Debug("Environment variable loaded",
			slog.String("env_var", key),
			slog.String("value", value),
		)
	}
	return value
}

// getEnvAsInt retrieves an environment variable as integer or returns a default value
func getEnvAsInt(key string, defaultValue int) int {
	valueStr := os.Getenv(key)
	if valueStr == "" {
		return defaultValue
	}
	value, err := strconv.Atoi(valueStr)
	if err != nil {
		logger.Get().Warn("Invalid integer environment variable, using default",
			slog.String("env_var", key),
			slog.String("value", valueStr),
			slog.Int("default", defaultValue),
		)
		return defaultValue
	}
	return value
}

// keyContains checks if key contains any of the given substrings
func keyContains(key string, substrs ...string) bool {
	for _, s := range substrs {
		if len(key) >= len(s) {
			for i := 0; i <= len(key)-len(s); i++ {
				if key[i:i+len(s)] == s {
					return true
				}
			}
		}
	}
	return false
}
