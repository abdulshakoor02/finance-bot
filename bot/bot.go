package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/abdulshakoor/finance-bot/ai"
	"github.com/abdulshakoor/finance-bot/database"
	"github.com/abdulshakoor/finance-bot/logger"
	"github.com/abdulshakoor/finance-bot/models"
	tele "github.com/tucnak/telebot"
)

// Bot wraps the telebot instance
type Bot struct {
	bot              *tele.Bot
	db               *database.DB
	agent            *ai.Agent
	pendingDelete    map[int64]*PendingDelete  // userID -> pending delete state
	pendingTimezone  map[int64]bool            // userID -> waiting for timezone
	pendingReceipt   map[int64]*PendingReceipt // userID -> pending receipt confirm
	log              *slog.Logger
}

// PendingDelete holds the state for a pending delete operation
type PendingDelete struct {
	UserID       int64
	ProductMatch string
	Expenses     []ExpenseCandidate
	CreatedAt    time.Time
}

// ExpenseCandidate represents an expense available for deletion
type ExpenseCandidate struct {
	Index    int
	ID       string
	Amount   float64
	Currency string
	Category string
	Product  string
	Date     string
}

// PendingReceipt holds extracted expenses from a receipt awaiting confirmation
type PendingReceipt struct {
	UserID    int64
	Expenses  []models.Expense
	CreatedAt time.Time
}

// New creates a new bot instance
func New(token string, db *database.DB, agent *ai.Agent) (*Bot, error) {
	log := logger.WithComponent("bot")
	log.Info("Creating bot instance",
		slog.String("token_prefix", token[:8]+"..."),
	)

	settings := tele.Settings{
		Token:  token,
		Poller: &tele.LongPoller{Timeout: 10 * time.Second},
	}

	b, err := tele.NewBot(settings)
	if err != nil {
		log.Error("Failed to create telebot", slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to create bot: %w", err)
	}

	log.Info("Telebot instance created successfully")

	return &Bot{
		bot:              b,
		db:               db,
		agent:            agent,
		pendingDelete:    make(map[int64]*PendingDelete),
		pendingTimezone:  make(map[int64]bool),
		pendingReceipt:   make(map[int64]*PendingReceipt),
		log:              log,
	}, nil
}

// Start starts the bot
func (b *Bot) Start() {
	b.setupHandlers()
	b.log.Info("Bot handlers configured, starting polling")
	b.bot.Start()
}

// Stop stops the bot
func (b *Bot) Stop() {
	b.log.Info("Stopping bot")
	b.bot.Stop()
}

// setupHandlers configures all bot handlers
func (b *Bot) setupHandlers() {
	// Command handlers
	b.bot.Handle("/start", b.handleStart)
	b.bot.Handle("/register", b.handleRegister)
	b.bot.Handle("/help", b.handleHelp)
	b.bot.Handle("/expenses", b.handleExpenses)
	b.bot.Handle("/summary", b.handleSummary)
	b.bot.Handle("/delete", b.handleDelete)
	b.bot.Handle("/usage", b.handleUsage)
	b.bot.Handle("/timezone", b.handleTimezone)
	b.bot.Handle("/analyze", b.handleAnalyze)

	// Text message handler for expenses
	b.bot.Handle(tele.OnText, b.handleText)

	// Photo message handler for receipts
	b.bot.Handle(tele.OnPhoto, b.handlePhoto)

	b.log.Info("All handlers registered")
}

// handleStart handles the /start command
func (b *Bot) handleStart(m *tele.Message) {
	user := m.Sender
	userID := int64(user.ID)
	ctx := context.Background()

	b.log.Info("handleStart: /start command received",
		slog.Int64("user_id", userID),
		slog.String("username", user.Username),
		slog.String("first_name", user.FirstName),
	)

	// Check if user already exists
	existingUser, err := b.db.GetUserByUserID(ctx, userID)
	if err != nil {
		b.log.Error("handleStart: failed to check user",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Error checking registration. Please try again.")
		return
	}

	if existingUser != nil && existingUser.IsRegistered {
		b.log.Info("handleStart: existing user",
			slog.Int64("user_id", userID),
			slog.Bool("registered", existingUser.IsRegistered),
		)
		// Check if timezone is set
		settings, _ := b.db.GetSettings(ctx, userID)
		if settings == nil || settings.Timezone == "" || settings.Timezone == "UTC" {
			b.log.Info("handleStart: existing user needs timezone",
				slog.Int64("user_id", userID),
			)
			b.pendingTimezone[userID] = true
			b.bot.Send(m.Chat, fmt.Sprintf("Welcome back, %s! 👋\n\nPlease set your timezone so I can understand date queries correctly.\n\nExamples: Asia/Dubai, Asia/Kolkata, America/New_York, Europe/London\n\nReply with your timezone:", user.FirstName))
			return
		}
		b.log.Info("handleStart: existing user fully set up",
			slog.Int64("user_id", userID),
			slog.String("timezone", settings.Timezone),
		)
		b.bot.Send(m.Chat, fmt.Sprintf("Welcome back, %s! 👋\n\nI can help you track your expenses.\n\nJust send me an expense like:\n✅ 500 pizza\n✅ 200 uber\n✅ 1000 groceries\n\nUse /help to see all commands.", user.FirstName))
		return
	}

	// Create new user
	b.log.Info("handleStart: creating new user",
		slog.Int64("user_id", userID),
		slog.String("username", user.Username),
	)
	newUser := &models.User{
		UserID:       userID,
		ChatID:       int64(m.Chat.ID),
		Username:     user.Username,
		FirstName:    user.FirstName,
		LastName:     user.LastName,
		IsRegistered: true,
	}

	if err := b.db.CreateUser(ctx, newUser); err != nil {
		b.log.Error("handleStart: failed to create user",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Error registering user. Please try again.")
		return
	}

	// Create default settings
	settings := &models.Settings{
		UserID:          userID,
		DefaultCurrency: "USD",
		Timezone:        "UTC",
	}
	b.db.UpdateSettings(ctx, settings)

	// Ask for timezone
	b.pendingTimezone[userID] = true
	b.bot.Send(m.Chat, fmt.Sprintf("Welcome, %s! 🎉\n\nI'm your personal finance assistant.\n\nFirst, please set your timezone so I can understand queries like 'today' and 'last week' correctly.\n\nExamples: Asia/Dubai, Asia/Kolkata, America/New_York, Europe/London, UTC\n\nReply with your timezone:", user.FirstName))
}

// handleRegister handles the /register command
func (b *Bot) handleRegister(m *tele.Message) {
	b.log.Info("handleRegister: /register command",
		slog.Int64("user_id", int64(m.Sender.ID)),
	)
	b.handleStart(m)
}

// handleTimezone handles the /timezone command
func (b *Bot) handleTimezone(m *tele.Message) {
	userID := int64(m.Sender.ID)
	b.log.Info("handleTimezone: /timezone command",
		slog.Int64("user_id", userID),
	)
	b.pendingTimezone[userID] = true
	b.bot.Send(m.Chat, "⏰ Please send your timezone.\n\nExamples: Asia/Dubai, Asia/Kolkata, America/New_York, Europe/London, UTC")
}

// handleHelp handles the /help command
func (b *Bot) handleHelp(m *tele.Message) {
	b.log.Debug("handleHelp: /help command",
		slog.Int64("user_id", int64(m.Sender.ID)),
	)
	helpText := `📋 *Available Commands*

*Basic:*
/start - Start the bot
/register - Register as a new user
/help - Show this help message

*Expense Tracking (Natural Language):*
Just describe your expense naturally:
✅ bought pizza for 500
✅ spent 200 on uber
✅ paid 50 rupees for coffee

*Receipt Photos:*
📸 Simply send a photo of your receipt!
I'll automatically extract each item and ask you to confirm.
Reply 'yes' to save all, 'no' to discard, or correct any item.

*Query Your Spending:*
✅ what's my spend this week
✅ what did i spend today
✅ how much did i spend last month
✅ show expenses from April 1 to April 15

*Commands:*
/expenses - Show recent expenses
/summary - Show monthly summary by category
/delete <id> - Delete an expense
/timezone - Set your timezone (important for "today"/"this week" queries)
/analyze - AI spending analysis & savings recommendations

*AI Usage:*
/usage - Today's AI usage
/usage week - This week's AI usage
/usage month - This month's AI usage

The bot automatically categorizes your expenses using AI!
Type naturally - I'll understand! 🎯`
	b.bot.Send(m.Chat, helpText, tele.ModeMarkdown)
}

// handleText processes text messages (expenses or queries)
func (b *Bot) handleText(m *tele.Message) {
	startTime := time.Now()
	text := strings.TrimSpace(m.Text)
	userID := int64(m.Sender.ID)
	ctx := context.Background()

	b.log.Info("handleText: message received",
		slog.Int64("user_id", userID),
		slog.String("text", logger.MaskMessage(text, 100)),
		slog.String("chat_type", string(m.Chat.Type)),
		slog.Int("chat_id", int(m.Chat.ID)),
		slog.Int("message_id", int(m.ID)),
	)

	// Check if user is registered
	user, err := b.db.GetUserByUserID(ctx, userID)
	if err != nil || user == nil {
		b.log.Warn("handleText: unregistered user",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "Please /start the bot first to register.")
		return
	}

	// Check if user has a pending timezone operation
	if b.pendingTimezone[userID] {
		b.log.Debug("handleText: pending timezone", slog.Int64("user_id", userID))
		b.handleTimezoneResponse(m, text)
		return
	}

	// Check if user has a pending delete operation
	if pending, ok := b.pendingDelete[userID]; ok {
		b.log.Debug("handleText: pending delete",
			slog.Int64("user_id", userID),
			slog.String("product_match", pending.ProductMatch),
			slog.Int("candidates", len(pending.Expenses)),
		)
		b.handlePendingDelete(m, pending, text)
		return
	}

	// Check if user has a pending receipt confirmation
	if pending, ok := b.pendingReceipt[userID]; ok {
		b.log.Debug("handleText: pending receipt",
			slog.Int64("user_id", userID),
			slog.Int("pending_items", len(pending.Expenses)),
		)
		b.handleReceiptConfirm(m, pending, text)
		return
	}

	// Handle /stats and /usage commands
	if strings.HasPrefix(text, "/stats") || strings.HasPrefix(text, "/usage") {
		b.log.Debug("handleText: usage/stats command", slog.Int64("user_id", userID))
		b.handleUsageStats(m, text)
		return
	}

	// Get user timezone
	settings, _ := b.db.GetSettings(ctx, userID)
	timezone := "UTC"
	if settings != nil && settings.Timezone != "" {
		timezone = settings.Timezone
	}

	b.log.Info("handleText: sending to AI agent",
		slog.Int64("user_id", userID),
		slog.String("timezone", timezone),
	)

	// Use the AI agent to process the message
	agentCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	response, err := b.agent.Process(agentCtx, userID, text, timezone)
	if err != nil {
		b.log.Error("handleText: agent processing failed",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
			slog.Duration("duration", time.Since(startTime)),
		)
		b.bot.Send(m.Chat, "❌ Error: "+err.Error())
		return
	}

	// Check if response contains delete candidates
	if strings.HasPrefix(response, "DELETE_CANDIDATES:") {
		b.log.Debug("handleText: delete candidates response",
			slog.Int64("user_id", userID),
			slog.Int("response_length", len(response)),
		)
		b.handleDeleteCandidates(m, response)
		return
	}

	b.log.Info("handleText: sending response to user",
		slog.Int64("user_id", userID),
		slog.String("response_preview", logger.MaskMessage(response, 100)),
		slog.Duration("duration", time.Since(startTime)),
	)
	b.sendWithFallback(m.Chat, response)
}

// handlePhoto processes receipt images sent by the user
func (b *Bot) handlePhoto(m *tele.Message) {
	startTime := time.Now()
	userID := int64(m.Sender.ID)
	ctx := context.Background()

	b.log.Info("handlePhoto: photo received",
		slog.Int64("user_id", userID),
		slog.String("caption", m.Caption),
		slog.Int64("chat_id", m.Chat.ID),
		slog.Int("message_id", int(m.ID)),
	)

	// Check if user is registered
	user, err := b.db.GetUserByUserID(ctx, userID)
	if err != nil || user == nil {
		b.log.Warn("handlePhoto: unregistered user",
			slog.Int64("user_id", userID),
		)
		b.bot.Send(m.Chat, "Please /start the bot first to register.")
		return
	}

	// Get user timezone
	settings, _ := b.db.GetSettings(ctx, userID)
	timezone := "UTC"
	if settings != nil && settings.Timezone != "" {
		timezone = settings.Timezone
	}

	if m.Photo == nil {
		b.log.Warn("handlePhoto: m.Photo is nil", slog.Int64("user_id", userID))
		b.bot.Send(m.Chat, "❌ No photo found.")
		return
	}

	b.log.Debug("handlePhoto: photo details",
		slog.Int64("user_id", userID),
		slog.String("file_id", m.Photo.FileID),
		slog.Int("file_size", m.Photo.FileSize),
		slog.Int("width", m.Photo.Width),
		slog.Int("height", m.Photo.Height),
	)

	// Get the Telegram CDN URL for the image
	fileURL, err := b.bot.FileURLByID(m.Photo.FileID)
	b.log.Debug("handlePhoto: FileURLByID result",
		slog.String("url", fileURL),
		slog.Any("error", err),
	)

	// Download the image bytes from Telegram
	var imgBytes []byte

	if err == nil && fileURL != "" {
		// Download via HTTP from Telegram CDN
		b.log.Debug("handlePhoto: downloading via HTTP", slog.String("url", fileURL))
		resp, httpErr := http.Get(fileURL)
		if httpErr == nil && resp.StatusCode == http.StatusOK {
			imgBytes, httpErr = io.ReadAll(resp.Body)
			resp.Body.Close()
			if httpErr == nil {
				b.log.Debug("handlePhoto: HTTP download successful",
					slog.Int("bytes", len(imgBytes)),
				)
			} else {
				b.log.Error("handlePhoto: failed to read HTTP response body",
					slog.String("error", httpErr.Error()),
				)
			}
		} else if httpErr != nil {
			b.log.Error("handlePhoto: HTTP GET failed",
				slog.String("error", httpErr.Error()),
			)
		} else {
			b.log.Error("handlePhoto: HTTP non-200 status",
				slog.Int("status", resp.StatusCode),
			)
		}
	}

	// Fallback: download using Telegram bot API
	if len(imgBytes) == 0 {
		tempFile := fmt.Sprintf("/tmp/receipt_%d_%d.jpg", userID, time.Now().Unix())
		b.log.Debug("handlePhoto: trying fallback Download",
			slog.String("temp_file", tempFile),
		)
		if err := b.bot.Download(&m.Photo.File, tempFile); err != nil {
			b.log.Error("handlePhoto: fallback Download failed",
				slog.String("error", err.Error()),
				slog.String("temp_file", tempFile),
			)
			b.bot.Send(m.Chat, "❌ Failed to download image.")
			return
		}
		defer os.Remove(tempFile)

		imgBytes, err = os.ReadFile(tempFile)
		if err != nil {
			b.log.Error("handlePhoto: ReadFile failed",
				slog.String("error", err.Error()),
				slog.String("temp_file", tempFile),
			)
			b.bot.Send(m.Chat, "❌ Failed to read image.")
			return
		}
		b.log.Debug("handlePhoto: fallback download successful",
			slog.Int("bytes", len(imgBytes)),
		)
	}

	// Upload image to a public hosting service that crof.ai can access
	b.log.Debug("handlePhoto: uploading image to hosting service",
		slog.Int("image_bytes", len(imgBytes)),
	)
	uploadedURL, err := uploadImage(imgBytes)
	if err != nil {
		b.log.Error("handlePhoto: uploadImage failed",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
			slog.Duration("duration", time.Since(startTime)),
		)
		b.bot.Send(m.Chat, "❌ Failed to process image.")
		return
	}
	b.log.Info("handlePhoto: image uploaded successfully",
		slog.Int64("user_id", userID),
		slog.String("uploaded_url", uploadedURL),
		slog.Duration("upload_duration", time.Since(startTime)),
	)

	b.processReceiptImage(ctx, m, userID, uploadedURL, timezone)
}

// processReceiptImage sends image URL to AI and handles the response
func (b *Bot) processReceiptImage(ctx context.Context, m *tele.Message, userID int64, imageURL, timezone string) {
	startTime := time.Now()

	b.log.Info("processReceiptImage: starting",
		slog.Int64("user_id", userID),
		slog.String("image_url", imageURL),
		slog.String("timezone", timezone),
	)

	// Optional caption from user
	caption := ""
	if m.Caption != "" {
		caption = m.Caption
	}

	b.bot.Send(m.Chat, "📸 Processing receipt...")

	// Send to AI for extraction
	agentCtx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()

	b.log.Debug("processReceiptImage: calling agent.ProcessImage")
	expenses, err := b.agent.ProcessImage(agentCtx, userID, imageURL, caption, timezone)
	if err != nil {
		b.log.Error("processReceiptImage: ProcessImage failed",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
			slog.Duration("duration", time.Since(startTime)),
		)
		b.bot.Send(m.Chat, "❌ Could not read receipt: "+err.Error()+"\n\nTry typing the expense manually.")
		return
	}

	b.log.Info("processReceiptImage: extracted expenses",
		slog.Int64("user_id", userID),
		slog.Int("count", len(expenses)),
		slog.Duration("duration", time.Since(startTime)),
	)

	if len(expenses) == 0 {
		b.bot.Send(m.Chat, "❌ No items found in receipt. Try typing the expense manually.")
		return
	}

	// Store pending receipt for confirmation
	b.pendingReceipt[userID] = &PendingReceipt{
		UserID:    userID,
		Expenses:  expenses,
		CreatedAt: time.Now(),
	}

	// Show extracted items to user
	var sb strings.Builder
	sb.WriteString("📸 I found these items in your receipt:\n\n")
	for i, exp := range expenses {
		sb.WriteString(fmt.Sprintf("%d. %s - %.2f %s (%s)\n", i+1, exp.ProductName, exp.Amount, exp.Currency, exp.Category))
	}
	sb.WriteString("\nReply with:\n")
	sb.WriteString("• 'yes' to save all\n")
	sb.WriteString("• 'no' or 'cancel' to discard\n")
	sb.WriteString("• Corrections like 'item 2 is 50 not 45'")

	b.bot.Send(m.Chat, sb.String())
}

// handleReceiptConfirm handles user confirmation for receipt extraction
func (b *Bot) handleReceiptConfirm(m *tele.Message, pending *PendingReceipt, text string) {
	startTime := time.Now()
	textLower := strings.ToLower(strings.TrimSpace(text))
	userID := int64(m.Sender.ID)
	ctx := context.Background()

	b.log.Info("handleReceiptConfirm: user response",
		slog.Int64("user_id", userID),
		slog.String("response", text),
		slog.Int("pending_items", len(pending.Expenses)),
	)

	// Cancel
	if textLower == "no" || textLower == "cancel" || textLower == "n" {
		delete(b.pendingReceipt, userID)
		b.log.Info("handleReceiptConfirm: receipt discarded",
			slog.Int64("user_id", userID),
		)
		b.bot.Send(m.Chat, "❌ Receipt discarded.")
		return
	}

	// Confirm and save all
	if textLower == "yes" || textLower == "y" || textLower == "confirm" {
		b.log.Info("handleReceiptConfirm: user confirmed saving",
			slog.Int64("user_id", userID),
			slog.Int("items", len(pending.Expenses)),
		)
		var results []string
		successCount := 0
		failCount := 0
		for _, exp := range pending.Expenses {
			expense := &models.Expense{
				UserID:      userID,
				Amount:      exp.Amount,
				Currency:    exp.Currency,
				ProductName: exp.ProductName,
				Category:    exp.Category,
			}
			if err := b.db.CreateExpense(ctx, expense); err != nil {
				results = append(results, fmt.Sprintf("❌ Error saving %s: %v", exp.ProductName, err))
				b.log.Error("handleReceiptConfirm: failed to save expense",
					slog.Int64("user_id", userID),
					slog.String("product", exp.ProductName),
					slog.String("error", err.Error()),
				)
				failCount++
				continue
			}
			results = append(results, fmt.Sprintf("✅ Saved: %.2f %s on %s (%s)",
				expense.Amount, expense.Currency, expense.ProductName, expense.Category))
			successCount++
		}
		delete(b.pendingReceipt, userID)
		b.bot.Send(m.Chat, strings.Join(results, "\n"))
		b.log.Info("handleReceiptConfirm: all items processed",
			slog.Int64("user_id", userID),
			slog.Int("success", successCount),
			slog.Int("failed", failCount),
			slog.Duration("duration", time.Since(startTime)),
		)
		return
	}

	// Correction - user wants to modify something
	b.log.Info("handleReceiptConfirm: user correction",
		slog.Int64("user_id", userID),
		slog.String("correction", text),
	)
	b.bot.Send(m.Chat, "🔄 Re-processing with your correction...")

	// Build context of current extraction + user correction
	var currentContext strings.Builder
	currentContext.WriteString("Previously extracted items:\n")
	for i, exp := range pending.Expenses {
		currentContext.WriteString(fmt.Sprintf("%d. %s - %.2f %s (%s)\n", i+1, exp.ProductName, exp.Amount, exp.Currency, exp.Category))
	}

	// Get timezone
	settings, _ := b.db.GetSettings(ctx, userID)
	timezone := "UTC"
	if settings != nil && settings.Timezone != "" {
		timezone = settings.Timezone
	}

	agentCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	// Use agent to apply corrections
	prompt := fmt.Sprintf(`User has a receipt with these extracted items:
%s

User said this correction: "%s"

Please output the corrected list as a JSON array: [{"amount": number, "product": "name", "currency": "USD", "category": "Food"}]. If the correction removes an item, omit it. Only output valid JSON.`,
		currentContext.String(), text)

	b.log.Debug("handleReceiptConfirm: sending correction to agent",
		slog.String("prompt_preview", logger.MaskMessage(prompt, 200)),
	)
	response, err := b.agent.Process(agentCtx, userID, prompt, timezone)
	if err != nil {
		b.log.Error("handleReceiptConfirm: agent correction failed",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Could not apply correction. Please try again or type 'yes' to save as-is, 'no' to cancel.")
		return
	}

	// Try to parse the response as expenses
	// The LLM might return raw JSON or a conversational response
	extracted := b.tryParseExpenseCorrection(response)
	if len(extracted) > 0 {
		b.log.Info("handleReceiptConfirm: correction parsed successfully",
			slog.Int64("user_id", userID),
			slog.Int("corrected_items", len(extracted)),
		)
		// Update pending with corrected expenses
		b.pendingReceipt[userID] = &PendingReceipt{
			UserID:    userID,
			Expenses:  extracted,
			CreatedAt: time.Now(),
		}

		var sb strings.Builder
		sb.WriteString("📸 Corrected items:\n\n")
		for i, exp := range extracted {
			sb.WriteString(fmt.Sprintf("%d. %s - %.2f %s (%s)\n", i+1, exp.ProductName, exp.Amount, exp.Currency, exp.Category))
		}
		sb.WriteString("\nReply 'yes' to save, 'no' to discard, or give more corrections.")
		b.bot.Send(m.Chat, sb.String())
	} else {
		b.log.Warn("handleReceiptConfirm: could not parse correction",
			slog.Int64("user_id", userID),
			slog.String("agent_response", logger.MaskMessage(response, 200)),
		)
		b.bot.Send(m.Chat, "❌ Could not understand correction.\n\nCurrent items:\n"+currentContext.String()+"\nReply 'yes' to save as-is, 'no' to discard.")
	}
}

// tryParseExpenseCorrection attempts to parse LLM correction response into expenses
func (b *Bot) tryParseExpenseCorrection(text string) []models.Expense {
	// Try to find JSON array in the text
	start := strings.Index(text, "[")
	end := strings.LastIndex(text, "]")
	if start == -1 || end == -1 || end <= start {
		return nil
	}

	jsonStr := text[start : end+1]
	var parsed []struct {
		Amount   float64 `json:"amount"`
		Product  string  `json:"product"`
		Currency string  `json:"currency"`
		Category string  `json:"category"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &parsed); err != nil {
		return nil
	}

	var expenses []models.Expense
	for _, p := range parsed {
		currency := p.Currency
		if currency == "" {
			currency = "USD"
		}
		expenses = append(expenses, models.Expense{
			Amount:      p.Amount,
			ProductName: strings.TrimSpace(p.Product),
			Currency:    currency,
			Category:    p.Category,
		})
	}
	return expenses
}

// handleTimezoneResponse handles user timezone input
func (b *Bot) handleTimezoneResponse(m *tele.Message, text string) {
	userID := int64(m.Sender.ID)
	ctx := context.Background()

	b.log.Info("handleTimezoneResponse: user input",
		slog.Int64("user_id", userID),
		slog.String("timezone_input", text),
	)

	// Validate timezone
	_, err := time.LoadLocation(text)
	if err != nil {
		b.log.Warn("handleTimezoneResponse: invalid timezone",
			slog.Int64("user_id", userID),
			slog.String("input", text),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Invalid timezone. Try one of these:\nAsia/Dubai\nAsia/Kolkata\nAmerica/New_York\nEurope/London\nUTC\n\nOr check: https://en.wikipedia.org/wiki/List_of_tz_database_time_zones")
		return
	}

	// Store timezone
	settings := &models.Settings{
		UserID:   userID,
		Timezone: text,
	}
	if err := b.db.UpdateSettings(ctx, settings); err != nil {
		b.log.Error("handleTimezoneResponse: failed to save timezone",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Error saving timezone. Please try again.")
		return
	}

	delete(b.pendingTimezone, userID)
	b.log.Info("handleTimezoneResponse: timezone saved",
		slog.Int64("user_id", userID),
		slog.String("timezone", text),
	)

	// Check if this is a new user (first time setting timezone)
	user, _ := b.db.GetUserByUserID(ctx, userID)
	if user != nil {
		b.bot.Send(m.Chat, fmt.Sprintf("✅ Timezone set to %s!\n\nI can help you track your expenses.\n\nJust send me an expense like:\n✅ 500 pizza\n✅ 200 uber\n✅ 1000 groceries\n\nUse /help to see all commands.", text))
	} else {
		b.bot.Send(m.Chat, fmt.Sprintf("✅ Timezone updated to %s!", text))
	}
}

// handleAnalyze handles the /analyze command
func (b *Bot) handleAnalyze(m *tele.Message) {
	startTime := time.Now()
	userID := int64(m.Sender.ID)
	ctx := context.Background()

	b.log.Info("handleAnalyze: /analyze command",
		slog.Int64("user_id", userID),
	)

	// Check if user is registered
	user, err := b.db.GetUserByUserID(ctx, userID)
	if err != nil || user == nil {
		b.bot.Send(m.Chat, "Please /start the bot first to register.")
		return
	}

	b.bot.Send(m.Chat, "📊 Analyzing your spending data... This may take a moment.")

	// Get comprehensive spending analysis from DB
	analysis, err := b.db.GetSpendingAnalysis(ctx, userID)
	if err != nil {
		b.log.Error("handleAnalyze: failed to get spending analysis",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Error analyzing spending data: "+err.Error())
		return
	}

	if analysis.TotalTransactions == 0 {
		b.bot.Send(m.Chat, "📭 No expenses found yet. Start tracking your spending and then run /analyze!")
		return
	}

	// Send to AI for recommendations
	agentCtx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()

	b.log.Debug("handleAnalyze: sending to agent for analysis",
		slog.Int64("user_id", userID),
		slog.Int("total_transactions", analysis.TotalTransactions),
	)
	response, err := b.agent.AnalyzeSpending(agentCtx, userID, analysis)
	if err != nil {
		b.log.Error("handleAnalyze: agent analysis failed",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
			slog.Duration("duration", time.Since(startTime)),
		)
		b.bot.Send(m.Chat, "❌ Error getting AI analysis: "+err.Error())
		return
	}

	b.log.Info("handleAnalyze: analysis complete",
		slog.Int64("user_id", userID),
		slog.Int("response_length", len(response)),
		slog.Duration("duration", time.Since(startTime)),
	)

	// Send response with error handling and chunking (Telegram 4096 char limit)
	b.sendWithFallback(m.Chat, response)
}

// handlePendingDelete handles user response to a pending delete confirmation
func (b *Bot) handlePendingDelete(m *tele.Message, pending *PendingDelete, text string) {
	startTime := time.Now()
	textLower := strings.ToLower(text)
	userID := int64(m.Sender.ID)

	b.log.Info("handlePendingDelete: user response",
		slog.Int64("user_id", userID),
		slog.String("response", text),
		slog.Int("candidates", len(pending.Expenses)),
		slog.String("product_match", pending.ProductMatch),
	)

	// Check for cancel
	if textLower == "cancel" || textLower == "no" || textLower == "❌ cancel" {
		delete(b.pendingDelete, userID)
		b.log.Info("handlePendingDelete: cancelled", slog.Int64("user_id", userID))
		b.bot.Send(m.Chat, "❌ Delete cancelled.")
		return
	}

	// Check for simple confirmation (yes, confirm, etc.)
	if textLower == "yes" || textLower == "confirm" || textLower == "y" || textLower == "✅ yes" {
		// Delete the first/default expense
		if len(pending.Expenses) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, err := b.agent.DeleteExpenseByID(ctx, userID, pending.Expenses[0].ID)
			delete(b.pendingDelete, userID)
			if err != nil {
				b.log.Error("handlePendingDelete: failed to delete",
					slog.Int64("user_id", userID),
					slog.String("expense_id", pending.Expenses[0].ID),
					slog.String("error", err.Error()),
				)
				b.bot.Send(m.Chat, "❌ Error deleting: "+err.Error())
			} else {
				exp := pending.Expenses[0]
				b.log.Info("handlePendingDelete: deleted first expense",
					slog.Int64("user_id", userID),
					slog.String("expense_id", exp.ID),
					slog.Float64("amount", exp.Amount),
					slog.String("product", exp.Product),
				)
				b.bot.Send(m.Chat, fmt.Sprintf("✅ Deleted: %.2f %s on %s (%s)",
					exp.Amount, exp.Currency, exp.Product, exp.Category))
			}
		} else {
			delete(b.pendingDelete, userID)
			b.bot.Send(m.Chat, "❌ No expenses to delete.")
		}
		return
	}

	// User is providing modified input - use AI to decide which expense to delete
	b.log.Info("handlePendingDelete: user wants to specify which expense",
		slog.Int64("user_id", userID),
		slog.String("input", text),
	)

	// Get user timezone
	settings, _ := b.db.GetSettings(context.Background(), userID)
	timezone := "UTC"
	if settings != nil && settings.Timezone != "" {
		timezone = settings.Timezone
	}

	// Build context for AI
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Create a modified prompt with context
	prompt := fmt.Sprintf(`User wants to delete an expense. They said: "%s"

Previously found expenses for "%s":
%s

Determine which expense to delete based on user's response. They might specify:
- By number (1, 2, 3...)
- By amount (500, 300...)
- By date (yesterday, today...)
- By description (the second one, the expensive one...)

Respond with ONLY the index number (1, 2, 3...) of the expense to delete. If unclear, respond with "1".`,
		text, pending.ProductMatch, formatExpensesForAI(pending.Expenses))

	// Call agent to get the decision
	response, err := b.agent.Process(ctx, userID, prompt, timezone)
	if err != nil {
		b.log.Error("handlePendingDelete: agent processing failed",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Error processing your request. Please try again.")
		return
	}

	// Parse the response to get index
	index := 1 // default to first
	response = strings.TrimSpace(response)
	if strings.ContainsAny(response, "123456789") {
		// Try to extract number
		for _, c := range response {
			if c >= '1' && c <= '9' {
				index = int(c - '0')
				break
			}
		}
	}

	// Make sure index is valid
	if index < 1 || index > len(pending.Expenses) {
		index = 1
	}

	// Delete the selected expense
	exp := pending.Expenses[index-1]
	_, err = b.agent.DeleteExpenseByID(ctx, userID, exp.ID)
	delete(b.pendingDelete, userID)
	if err != nil {
		b.log.Error("handlePendingDelete: failed to delete selected expense",
			slog.Int64("user_id", userID),
			slog.String("expense_id", exp.ID),
			slog.Int("index", index),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Error deleting: "+err.Error())
	} else {
		b.log.Info("handlePendingDelete: deleted selected expense",
			slog.Int64("user_id", userID),
			slog.String("expense_id", exp.ID),
			slog.Int("index", index),
			slog.Duration("duration", time.Since(startTime)),
		)
		b.bot.Send(m.Chat, fmt.Sprintf("✅ Deleted: %.2f %s on %s (%s)",
			exp.Amount, exp.Currency, exp.Product, exp.Category))
	}
}

// formatExpensesForAI formats expenses for AI context
func formatExpensesForAI(expenses []ExpenseCandidate) string {
	var sb strings.Builder
	for i, exp := range expenses {
		sb.WriteString(fmt.Sprintf("%d. %s - %.2f %s (%s) - %s\n",
			i+1, exp.Product, exp.Amount, exp.Currency, exp.Category, exp.Date))
	}
	return sb.String()
}

// handleDeleteCandidates shows delete candidates with inline keyboard
func (b *Bot) handleDeleteCandidates(m *tele.Message, response string) {
	userID := int64(m.Sender.ID)

	b.log.Info("handleDeleteCandidates: parsing response",
		slog.Int64("user_id", userID),
		slog.Int("response_length", len(response)),
	)

	lines := strings.Split(response, "\n")

	var productMatch string
	var candidates []ExpenseCandidate

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "PRODUCT:") {
			productMatch = strings.TrimPrefix(line, "PRODUCT:")
			continue
		}
		if strings.HasPrefix(line, "DELETE_CANDIDATES:") {
			continue
		}
		if line == "" {
			continue
		}

		// Parse: index|ID|amount|currency|category|product|date
		parts := strings.Split(line, "|")
		if len(parts) >= 7 {
			idx, _ := strconv.Atoi(parts[0])
			amount, _ := strconv.ParseFloat(parts[2], 64)
			candidates = append(candidates, ExpenseCandidate{
				Index:    idx,
				ID:       parts[1],
				Amount:   amount,
				Currency: parts[3],
				Category: parts[4],
				Product:  parts[5],
				Date:     parts[6],
			})
		}
	}

	if len(candidates) == 0 {
		b.log.Warn("handleDeleteCandidates: no candidates parsed",
			slog.Int64("user_id", userID),
		)
		b.bot.Send(m.Chat, "❌ No matching expenses found.")
		return
	}

	b.log.Info("handleDeleteCandidates: parsed candidates",
		slog.Int64("user_id", userID),
		slog.Int("count", len(candidates)),
		slog.String("product_match", productMatch),
	)

	// Store pending delete
	b.pendingDelete[userID] = &PendingDelete{
		UserID:       userID,
		ProductMatch: productMatch,
		Expenses:     candidates,
		CreatedAt:    time.Now(),
	}

	// Build message with inline keyboard
	var sb strings.Builder
	sb.WriteString("🗑️ *Delete Expense*\n\n")
	sb.WriteString(fmt.Sprintf("Found %d matching expense(s):\n\n", len(candidates)))

	for _, exp := range candidates {
		sb.WriteString(fmt.Sprintf("%d. %s - %.2f %s (%s) - %s\n",
			exp.Index, exp.Product, exp.Amount, exp.Currency, exp.Category, exp.Date))
	}

	sb.WriteString("\n*Choose an option:*\n")
	sb.WriteString("• Type 'yes' to delete the first one\n")
	sb.WriteString("• Type 'no' or 'cancel' to cancel\n")
	sb.WriteString("• Or describe which one: 'delete the 300 one' or 'delete the second one'")

	b.bot.Send(m.Chat, sb.String(), &tele.SendOptions{
		ParseMode:             tele.ModeMarkdown,
		DisableWebPagePreview: true,
	})
}

// handleCallback handles inline keyboard button clicks
func (b *Bot) handleCallback(c *tele.Callback) {
	data := c.Data
	userID := int64(c.Sender.ID)

	b.log.Info("handleCallback: callback received",
		slog.Int64("user_id", userID),
		slog.String("data", data),
	)

	// Check if it's a cancel
	if data == "del_cancel" {
		delete(b.pendingDelete, userID)
		b.log.Info("handleCallback: delete cancelled", slog.Int64("user_id", userID))
		b.bot.Send(c.Message.Chat, "❌ Delete cancelled.")
		b.bot.Respond(c, &tele.CallbackResponse{Text: "Cancelled"})
		return
	}

	// Parse: del_<index>_<expenseID>
	if strings.HasPrefix(data, "del_") {
		parts := strings.Split(data, "_")
		if len(parts) >= 3 {
			expenseID := parts[len(parts)-1]

			// Delete the expense
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			_, err := b.agent.DeleteExpenseByID(ctx, userID, expenseID)
			delete(b.pendingDelete, userID)

			if err != nil {
				b.log.Error("handleCallback: failed to delete expense",
					slog.Int64("user_id", userID),
					slog.String("expense_id", expenseID),
					slog.String("error", err.Error()),
				)
				b.bot.Send(c.Message.Chat, "❌ Error deleting: "+err.Error())
			} else {
				b.log.Info("handleCallback: expense deleted",
					slog.Int64("user_id", userID),
					slog.String("expense_id", expenseID),
				)
				b.bot.Send(c.Message.Chat, "✅ Expense deleted successfully!")
			}
			b.bot.Respond(c, &tele.CallbackResponse{Text: "Deleted!"})
			return
		}
	}

	b.bot.Respond(c, &tele.CallbackResponse{Text: "Unknown action"})
}

// handleExpenses shows recent expenses
func (b *Bot) handleExpenses(m *tele.Message) {
	userID := int64(m.Sender.ID)
	b.log.Debug("handleExpenses: /expenses command", slog.Int64("user_id", userID))

	user, err := b.db.GetUserByUserID(context.Background(), userID)
	if err != nil || user == nil {
		b.bot.Send(m.Chat, "Please /start the bot first to register.")
		return
	}

	expenses, err := b.db.GetExpensesByUserID(context.Background(), userID, 10)
	if err != nil {
		b.log.Error("handleExpenses: failed to fetch expenses",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Error fetching expenses.")
		return
	}

	if len(expenses) == 0 {
		b.bot.Send(m.Chat, "No expenses found. Start tracking by sending: *500 pizza*", tele.ModeMarkdown)
		return
	}

	b.log.Debug("handleExpenses: sending expenses",
		slog.Int64("user_id", userID),
		slog.Int("count", len(expenses)),
	)

	var sb strings.Builder
	sb.WriteString("📋 *Recent Expenses*\n\n")
	for _, exp := range expenses {
		sb.WriteString(fmt.Sprintf("💸 $%.2f - %s\n🏷️ %s\n📅 %s\n\n",
			exp.Amount, exp.ProductName, exp.Category, exp.CreatedAt.Format("Jan 02, 15:04")))
	}

	b.bot.Send(m.Chat, sb.String(), tele.ModeMarkdown)
}

// handleSummary shows monthly summary
func (b *Bot) handleSummary(m *tele.Message) {
	userID := int64(m.Sender.ID)
	b.log.Debug("handleSummary: /summary command", slog.Int64("user_id", userID))

	user, err := b.db.GetUserByUserID(context.Background(), userID)
	if err != nil || user == nil {
		b.bot.Send(m.Chat, "Please /start the bot first to register.")
		return
	}

	// Get current month expenses
	now := time.Now()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	monthEnd := monthStart.AddDate(0, 1, 0).Add(-time.Second)

	expenses, err := b.db.GetExpensesByUserIDAndDateRange(context.Background(), userID, monthStart, monthEnd)
	if err != nil {
		b.log.Error("handleSummary: failed to fetch expenses",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Error fetching summary.")
		return
	}

	if len(expenses) == 0 {
		b.bot.Send(m.Chat, "No expenses this month. Start tracking by sending: *500 pizza*", tele.ModeMarkdown)
		return
	}

	// Calculate totals by category
	categoryTotals := make(map[string]float64)
	var total float64
	for _, exp := range expenses {
		categoryTotals[exp.Category] += exp.Amount
		total += exp.Amount
	}

	b.log.Debug("handleSummary: calculated summary",
		slog.Int64("user_id", userID),
		slog.Float64("total", total),
		slog.Int("transactions", len(expenses)),
		slog.Int("categories", len(categoryTotals)),
	)

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("📊 *Monthly Summary* (%s)\n\n", now.Format("January 2006")))

	for category, amount := range categoryTotals {
		percentage := (amount / total) * 100
		sb.WriteString(fmt.Sprintf("📈 %s: $%.2f (%.1f%%)\n", category, amount, percentage))
	}

	sb.WriteString(fmt.Sprintf("\n*Total: $%.2f*\n*Transactions: %d*", total, len(expenses)))

	b.bot.Send(m.Chat, sb.String(), tele.ModeMarkdown)
}

// handleDelete deletes an expense
func (b *Bot) handleDelete(m *tele.Message) {
	userID := int64(m.Sender.ID)
	b.log.Info("handleDelete: /delete command",
		slog.Int64("user_id", userID),
		slog.String("payload", m.Payload),
	)

	user, err := b.db.GetUserByUserID(context.Background(), userID)
	if err != nil || user == nil {
		b.bot.Send(m.Chat, "Please /start the bot first to register.")
		return
	}

	// Get the text after /delete command
	text := strings.TrimSpace(m.Payload)
	if text == "" {
		b.bot.Send(m.Chat, "Usage: /delete <expense_id>\n\nUse /expenses to see IDs.")
		return
	}

	if err := b.db.DeleteExpense(context.Background(), userID, text); err != nil {
		b.log.Error("handleDelete: failed to delete expense",
			slog.Int64("user_id", userID),
			slog.String("expense_id", text),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Error deleting expense. Make sure the ID is correct.")
		return
	}

	b.log.Info("handleDelete: expense deleted",
		slog.Int64("user_id", userID),
		slog.String("expense_id", text),
	)
	b.bot.Send(m.Chat, "✅ Expense deleted successfully!")
}

// handleUsage shows AI usage stats
func (b *Bot) handleUsage(m *tele.Message) {
	userID := int64(m.Sender.ID)
	b.log.Debug("handleUsage: /usage command", slog.Int64("user_id", userID))

	user, err := b.db.GetUserByUserID(context.Background(), userID)
	if err != nil || user == nil {
		b.bot.Send(m.Chat, "Please /start the bot first to register.")
		return
	}

	now := time.Now()
	periodType := "daily"
	periodStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	periodName := "Today"

	// Check for arguments in payload
	args := strings.TrimSpace(m.Payload)
	if args != "" {
		switch args {
		case "week":
			periodType = "weekly"
			periodStart = getWeekStart(now)
			periodName = "This Week"
		case "month":
			periodType = "monthly"
			periodStart = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
			periodName = "This Month"
		}
	}

	stats, err := b.db.GetAIUsageStats(context.Background(), userID, periodType, periodStart)
	if err != nil {
		b.log.Error("handleUsage: failed to fetch stats",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Error fetching usage stats.")
		return
	}

	if stats == nil || stats.TotalInteractions == 0 {
		b.bot.Send(m.Chat, fmt.Sprintf("🤖 *%s AI Usage*\n\nNo AI interactions yet.", periodName), tele.ModeMarkdown)
		return
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("🤖 *%s AI Usage*\n\n", periodName))
	sb.WriteString(fmt.Sprintf("📊 Total Interactions: %d\n", stats.TotalInteractions))
	sb.WriteString(fmt.Sprintf("✅ Successful: %d\n", stats.SuccessfulInteractions))
	sb.WriteString(fmt.Sprintf("❌ Failed: %d\n", stats.FailedInteractions))
	sb.WriteString(fmt.Sprintf("⏱️ Avg Response Time: %.0fms\n\n", stats.AvgResponseTimeMs))

	sb.WriteString("*Category Breakdown:*\n")

	// Define emoji mapping for known categories
	emojiMap := map[string]string{
		"expense_saved": "💰",
		"query":         "🔍",
		"delete":        "🗑️",
		"LLM_API":       "🤖",
	}

	// Iterate over the CategoryBreakdown map
	if len(stats.CategoryBreakdown) > 0 {
		for category, count := range stats.CategoryBreakdown {
			if count > 0 {
				emoji := emojiMap[category]
				if emoji == "" {
					emoji = "📊" // default emoji
				}
				sb.WriteString(fmt.Sprintf("%s %s: %d\n", emoji, category, count))
			}
		}
	} else {
		sb.WriteString("No category data available.\n")
	}

	b.bot.Send(m.Chat, sb.String(), tele.ModeMarkdown)
}

// parseExpense parses text like "500 pizza" into an expense
func parseExpense(text string) (*models.Expense, error) {
	// Remove extra spaces
	text = strings.TrimSpace(text)

	// Regex to match: number followed by text
	// Examples: "500 pizza", "200 uber", "1000.50 groceries"
	re := regexp.MustCompile(`^(\d+(?:\.\d+)?)\s+(.+)$`)
	matches := re.FindStringSubmatch(text)

	if len(matches) != 3 {
		return nil, fmt.Errorf("invalid format")
	}

	amount, err := strconv.ParseFloat(matches[1], 64)
	if err != nil {
		return nil, fmt.Errorf("invalid amount")
	}

	productName := strings.TrimSpace(matches[2])
	if productName == "" {
		return nil, fmt.Errorf("missing product name")
	}

	return &models.Expense{
		Amount:      amount,
		ProductName: productName,
	}, nil
}

// getWeekStart returns the start of the week (Monday) for a given time
func getWeekStart(t time.Time) time.Time {
	weekday := int(t.Weekday())
	if weekday == 0 {
		weekday = 7 // Sunday = 7
	}
	// Subtract days to get to Monday
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).AddDate(0, 0, -(weekday - 1))
}

// handleUsageStats handles /stats and /usage commands
func (b *Bot) handleUsageStats(m *tele.Message, text string) {
	userID := int64(m.Sender.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Parse the period from command
	args := strings.TrimSpace(strings.TrimPrefix(text, "/stats"))
	args = strings.TrimSpace(strings.TrimPrefix(args, "/usage"))
	args = strings.TrimSpace(strings.TrimPrefix(args, "@"+m.Chat.Username))

	periodType := "monthly" // default
	if args == "today" || args == "day" {
		periodType = "daily"
	} else if args == "week" || args == "this week" {
		periodType = "weekly"
	} else if args == "month" || args == "this month" || args == "" {
		periodType = "monthly"
	}

	// Calculate period start and end
	now := time.Now()
	loc := now.Location()
	var periodStart time.Time

	switch periodType {
	case "daily":
		periodStart = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	case "weekly":
		periodStart = getWeekStart(now)
	case "monthly":
		periodStart = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	}

	// Get stats from database
	stats, err := b.db.GetAIUsageStats(ctx, userID, periodType, periodStart)
	if err != nil {
		b.log.Error("handleUsageStats: failed to fetch stats",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		b.bot.Send(m.Chat, "❌ Error fetching stats: "+err.Error())
		return
	}

	if stats == nil {
		periodName := periodType
		if periodType == "daily" {
			periodName = "today"
		} else if periodType == "weekly" {
			periodName = "this week"
		} else {
			periodName = "this month"
		}
		b.bot.Send(m.Chat, fmt.Sprintf("📊 AI Usage (%s)\n\nNo AI usage recorded yet.", periodName))
		return
	}

	// Format the response
	var sb strings.Builder
	periodName := periodType
	if periodType == "daily" {
		periodName = "Today"
	} else if periodType == "weekly" {
		periodName = "This Week"
	} else {
		periodName = "This Month"
	}

	sb.WriteString(fmt.Sprintf("📊 AI Usage (%s)\n\n", periodName))
	sb.WriteString(fmt.Sprintf("🤖 Total API Calls: %d\n", stats.TotalInteractions))
	sb.WriteString(fmt.Sprintf("✅ Successful: %d\n", stats.SuccessfulInteractions))
	sb.WriteString(fmt.Sprintf("❌ Failed: %d\n", stats.FailedInteractions))

	if stats.TotalInteractions > 0 {
		sb.WriteString(fmt.Sprintf("⏱️ Avg Response: %.0fms\n\n", stats.AvgResponseTimeMs))
	}

	// Show tool breakdown if available
	sb.WriteString("🔧 Tool Usage:\n")
	hasBreakdown := false

	if len(stats.CategoryBreakdown) > 0 {
		for category, count := range stats.CategoryBreakdown {
			if count > 0 {
				sb.WriteString(fmt.Sprintf("  • %s: %d\n", category, count))
				hasBreakdown = true
			}
		}
	}

	if !hasBreakdown {
		sb.WriteString("  (No breakdown available)\n")
	}

	b.bot.Send(m.Chat, sb.String())
}

// uploadImage uploads image bytes to a free file hosting service and returns the public URL
func uploadImage(imgBytes []byte) (string, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	// Add the required fields for freeimage.host API
	if err := writer.WriteField("key", "6d207e02198a847aa98d0a2a901485a5"); err != nil {
		return "", fmt.Errorf("failed to write key field: %w", err)
	}
	if err := writer.WriteField("action", "upload"); err != nil {
		return "", fmt.Errorf("failed to write action field: %w", err)
	}
	if err := writer.WriteField("format", "json"); err != nil {
		return "", fmt.Errorf("failed to write format field: %w", err)
	}

	fw, err := writer.CreateFormFile("source", "receipt.jpg")
	if err != nil {
		return "", fmt.Errorf("failed to create form file: %w", err)
	}
	if _, err := fw.Write(imgBytes); err != nil {
		return "", fmt.Errorf("failed to write image data: %w", err)
	}
	writer.Close()

	resp, err := http.Post("https://freeimage.host/api/1/upload", writer.FormDataContentType(), &buf)
	if err != nil {
		return "", fmt.Errorf("upload request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read upload response: %w", err)
	}

	var result struct {
		Image struct {
			URL string `json:"url"`
		} `json:"image"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("failed to parse upload response: %w (body: %s)", err, string(body))
	}

	if result.Image.URL == "" {
		return "", fmt.Errorf("empty URL in upload response: %s", string(body))
	}

	return result.Image.URL, nil
}

// sendWithFallback sends a message with error handling, markdown fallback, and chunking for Telegram's 4096 char limit
func (b *Bot) sendWithFallback(chat *tele.Chat, text string) {
	const maxLen = 4000 // Leave buffer for markdown chars

	if len(text) == 0 {
		return
	}

	if len(text) <= maxLen {
		if _, err := b.bot.Send(chat, text, tele.ModeMarkdown); err != nil {
			// Retry without markdown
			b.log.Warn("sendWithFallback: markdown send failed, retrying plain text",
				slog.String("error", err.Error()),
				slog.Int("text_length", len(text)),
			)
			if _, err := b.bot.Send(chat, text); err != nil {
				b.log.Error("sendWithFallback: plain text send also failed",
					slog.String("error", err.Error()),
				)
			}
		}
		return
	}

	// Chunk long messages
	b.log.Debug("sendWithFallback: chunking long message",
		slog.Int("total_length", len(text)),
	)
	chunkCount := 0
	for len(text) > 0 {
		chunkCount++
		chunk := text
		if len(chunk) > maxLen {
			// Break at natural boundary
			breakAt := strings.LastIndex(chunk[:maxLen], "\n\n")
			if breakAt < 1 {
				breakAt = strings.LastIndex(chunk[:maxLen], "\n")
			}
			if breakAt < 1 {
				breakAt = strings.LastIndex(chunk[:maxLen], ". ")
			}
			if breakAt < 1 {
				breakAt = maxLen
			}
			chunk = chunk[:breakAt]
		}
		if _, err := b.bot.Send(chat, chunk, tele.ModeMarkdown); err != nil {
			b.log.Warn("sendWithFallback: chunk markdown failed, retrying plain",
				slog.Int("chunk", chunkCount),
				slog.String("error", err.Error()),
			)
			if _, err := b.bot.Send(chat, chunk); err != nil {
				b.log.Error("sendWithFallback: chunk plain text also failed",
					slog.Int("chunk", chunkCount),
					slog.String("error", err.Error()),
				)
			}
		}
		text = text[len(chunk):]
	}
	b.log.Info("sendWithFallback: message sent",
		slog.Int("chunks", chunkCount),
		slog.Int("total_length", len(text)),
	)
}
