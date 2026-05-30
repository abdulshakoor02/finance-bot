package logger

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var (
	defaultLogger *slog.Logger
	initOnce      sync.Once
	logFile       *os.File
)

// Init initializes the global logger with both file and console output.
// Log files are stored in the given directory, rotated by date.
// level controls the minimum log level (DEBUG, INFO, WARN, ERROR).
func Init(logDir string, level string) error {
	var err error
	initOnce.Do(func() {
		err = initLogger(logDir, level)
	})
	return err
}

func initLogger(logDir, levelStr string) error {
	// Create log directory
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return fmt.Errorf("failed to create log directory: %w", err)
	}

	// Parse log level
	var level slog.Level
	switch strings.ToUpper(levelStr) {
	case "DEBUG":
		level = slog.LevelDebug
	case "WARN":
		level = slog.LevelWarn
	case "ERROR":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	// Open log file (append mode, date-stamped)
	logPath := filepath.Join(logDir, "finance-bot.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("failed to open log file: %w", err)
	}
	logFile = f

	// Create a multi-writer: console (stderr) + file
	mw := io.MultiWriter(os.Stderr, f)

	// Create handler with human-readable text format
	handler := slog.NewTextHandler(mw, &slog.HandlerOptions{
		Level:     level,
		AddSource: true,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			// Shorten source path for readability
			if a.Key == slog.SourceKey {
				if src, ok := a.Value.Any().(*slog.Source); ok {
					// Show only the last 3 path components
					parts := strings.Split(src.File, "/")
					if len(parts) > 3 {
						parts = parts[len(parts)-3:]
					}
					src.File = strings.Join(parts, "/")
					a.Value = slog.AnyValue(src)
				}
			}
			return a
		},
	})

	defaultLogger = slog.New(handler)
	slog.SetDefault(defaultLogger)

	return nil
}

// Get returns the global logger instance
func Get() *slog.Logger {
	if defaultLogger == nil {
		// Fallback if Init was not called
		defaultLogger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
			Level:     slog.LevelInfo,
			AddSource: true,
		}))
	}
	return defaultLogger
}

// Helper functions for structured logging with common attributes

// WithUserID returns a logger with user_id attribute
func WithUserID(userID int64) *slog.Logger {
	return Get().With(slog.Int64("user_id", userID))
}

// WithRequestID returns a logger with request_id attribute for tracing
func WithRequestID(requestID string) *slog.Logger {
	return Get().With(slog.String("request_id", requestID))
}

// WithComponent returns a logger with component attribute
func WithComponent(component string) *slog.Logger {
	return Get().With(slog.String("component", component))
}

// Close flushes and closes the log file
func Close() {
	if logFile != nil {
		logFile.Sync()
		logFile.Close()
	}
}

// MaskToken masks a token/API key for safe logging (shows first 4 and last 4 chars)
func MaskToken(token string) string {
	if len(token) <= 8 {
		return "****"
	}
	return token[:4] + "..." + token[len(token)-4:]
}

// MaskMessage truncates long messages for log readability
func MaskMessage(msg string, maxLen int) string {
	if len(msg) <= maxLen {
		return msg
	}
	return msg[:maxLen] + "..." + fmt.Sprintf("[%d more chars]", len(msg)-maxLen)
}
