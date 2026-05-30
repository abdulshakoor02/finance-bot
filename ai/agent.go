package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/abdulshakoor/finance-bot/config"
	"github.com/abdulshakoor/finance-bot/database"
	"github.com/abdulshakoor/finance-bot/logger"
	"github.com/abdulshakoor/finance-bot/models"
)

// Agent handles AI interactions for the finance bot
type Agent struct {
	cfg        *config.Config
	db         *database.DB
	model      string
	apiURL     string
	apiKey     string
	httpClient *http.Client
	log        *slog.Logger
}

// NewAgent creates a new AI agent instance
func NewAgent(cfg *config.Config, db *database.DB) *Agent {
	return &Agent{
		cfg:    cfg,
		db:     db,
		model:  cfg.LLMModel,
		apiURL: cfg.LLMURL,
		apiKey: cfg.LLMAPIKey,
		httpClient: &http.Client{
			Timeout: 300 * time.Second,
		},
		log: logger.WithComponent("ai-agent"),
	}
}

// LLMMessage represents a message in the OpenAI chat format
type LLMMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// LLMToolCall represents a tool call from the LLM response
type LLMToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// LLMChoice represents a choice from the LLM response
type LLMChoice struct {
	Index        int         `json:"index"`
	Message      LLMResponse `json:"message"`
	FinishReason string      `json:"finish_reason"`
}

// LLMResponse represents the response from the LLM API
type LLMResponse struct {
	Role             string        `json:"role"`
	Content          string        `json:"content"`
	ReasoningContent string        `json:"reasoning_content"`
	ToolCalls        []LLMToolCall `json:"tool_calls"`
}

// LLMAPIChatResponse is the top-level response from the OpenAI-compatible API
type LLMAPIChatResponse struct {
	ID      string      `json:"id"`
	Object  string      `json:"object"`
	Created int64       `json:"created"`
	Model   string      `json:"model"`
	Choices []LLMChoice `json:"choices"`
	Usage   *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage,omitempty"`
}

// LLMAPIChatRequest is the request body for the OpenAI-compatible API
type LLMAPIChatRequest struct {
	Model       string       `json:"model"`
	Messages    []LLMMessage `json:"messages"`
	Tools       []LLMTool    `json:"tools,omitempty"`
	ToolChoice  string       `json:"tool_choice,omitempty"`
	Temperature float64      `json:"temperature,omitempty"`
	MaxTokens   int          `json:"max_tokens,omitempty"`
}

// LLMTool describes a tool/function the LLM can call
type LLMTool struct {
	Type     string      `json:"type"`
	Function LLMFunction `json:"function"`
}

// LLMFunction describes a function in the tools definition
type LLMFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// logAIInteraction logs an AI interaction to the database
func (a *Agent) logAIInteraction(ctx context.Context, userID int64, productName, category string, responseTimeMs int64, success bool, errMsg string) {
	interaction := &models.AIInteraction{
		UserID:         userID,
		ProductName:    productName,
		Category:       category,
		ResponseTimeMs: responseTimeMs,
		Success:        success,
		ErrorMessage:   errMsg,
	}
	if err := a.db.LogAIInteraction(ctx, interaction); err != nil {
		a.log.Error("Failed to log AI interaction to DB",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
	}
}

// sendRequest sends a chat completion request to the LLM API
func (a *Agent) sendRequest(ctx context.Context, req LLMAPIChatRequest) (*LLMAPIChatResponse, error) {
	reqStart := time.Now()

	body, err := json.Marshal(req)
	if err != nil {
		a.log.Error("Failed to marshal LLM request", slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	// Log request details (truncated body for readability)
	msgCount := len(req.Messages)
	toolCount := len(req.Tools)
	a.log.Debug("Sending LLM request",
		slog.String("model", req.Model),
		slog.Int("messages", msgCount),
		slog.Int("tools", toolCount),
		slog.Float64("temperature", req.Temperature),
		slog.Int("max_tokens", req.MaxTokens),
		slog.String("url", a.apiURL+"/chat/completions"),
		slog.Int("body_size_bytes", len(body)),
	)

	httpReq, err := http.NewRequestWithContext(ctx, "POST", a.apiURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		a.log.Error("Failed to create HTTP request", slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		a.log.Error("LLM HTTP request failed",
			slog.String("error", err.Error()),
			slog.Duration("request_duration", time.Since(reqStart)),
		)
		return nil, fmt.Errorf("API request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		a.log.Error("Failed to read LLM response body", slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	httpDuration := time.Since(reqStart)

	if resp.StatusCode != 200 {
		a.log.Error("LLM API returned non-200 status",
			slog.Int("status_code", resp.StatusCode),
			slog.String("response_body", logger.MaskMessage(string(respBody), 500)),
			slog.Duration("duration", httpDuration),
		)
		return nil, fmt.Errorf("vision API returned status %d: %s", resp.StatusCode, string(respBody))
	}

	var apiResp LLMAPIChatResponse
	if err := json.Unmarshal(respBody, &apiResp); err != nil {
		a.log.Error("Failed to parse LLM response JSON",
			slog.String("error", err.Error()),
			slog.String("body_preview", logger.MaskMessage(string(respBody), 300)),
		)
		return nil, fmt.Errorf("failed to parse response: %w (body: %s)", err, string(respBody))
	}

	// Log response summary
	responsePreview := ""
	if len(apiResp.Choices) > 0 {
		responsePreview = logger.MaskMessage(apiResp.Choices[0].Message.Content, 100)
		toolCallCount := len(apiResp.Choices[0].Message.ToolCalls)
		if toolCallCount > 0 {
			toolNames := make([]string, 0, toolCallCount)
			for _, tc := range apiResp.Choices[0].Message.ToolCalls {
				toolNames = append(toolNames, tc.Function.Name)
			}
			a.log.Info("LLM response received",
				slog.String("model", apiResp.Model),
				slog.String("finish_reason", apiResp.Choices[0].FinishReason),
				slog.Int("tool_calls", toolCallCount),
				slog.Any("tools_called", toolNames),
				slog.Int("prompt_tokens", apiResp.Usage.PromptTokens),
				slog.Int("completion_tokens", apiResp.Usage.CompletionTokens),
				slog.Int("total_tokens", apiResp.Usage.TotalTokens),
				slog.Duration("duration", httpDuration),
			)
		} else {
			a.log.Info("LLM response received (text)",
				slog.String("model", apiResp.Model),
				slog.String("finish_reason", apiResp.Choices[0].FinishReason),
				slog.String("content_preview", responsePreview),
				slog.Int("prompt_tokens", apiResp.Usage.PromptTokens),
				slog.Int("completion_tokens", apiResp.Usage.CompletionTokens),
				slog.Int("total_tokens", apiResp.Usage.TotalTokens),
				slog.Duration("duration", httpDuration),
			)
		}
	}

	return &apiResp, nil
}

// Process processes a user message and returns a response
func (a *Agent) Process(ctx context.Context, userID int64, text, timezone string) (string, error) {
	startTime := time.Now()
	log := a.log.With(slog.Int64("user_id", userID))

	log.Info("Processing message",
		slog.String("text_preview", logger.MaskMessage(text, 100)),
		slog.String("timezone", timezone),
	)

	// Get today's date for context
	today := time.Now().Format("2006-01-02")

	systemPrompt := fmt.Sprintf(`You are a helpful finance assistant. Today is %s. User timezone: %s.

When the user mentions an expense (e.g., "500 pizza", "spent 200 on uber"), use the parse_expense tool to categorize it.
When the user asks about spending (e.g., "what did I spend this week", "show last month expenses"), use the get_spending_summary or get_expenses tools.
When the user asks to delete an expense, use the delete_expense tool.

If user says something that doesn't fit these tools, respond conversationally.`, today, timezone)

	// Build the tool definitions
	tools := []LLMTool{
		{
			Type: "function",
			Function: LLMFunction{
				Name:        "parse_expense",
				Description: "Parse and save an expense from natural language",
				Parameters: json.RawMessage(`{
					"type": "object",
					"properties": {
						"text": {"type": "string", "description": "The expense text from user"}
					},
					"required": ["text"]
				}`),
			},
		},
		{
			Type: "function",
			Function: LLMFunction{
				Name:        "get_spending_summary",
				Description: "Get spending summary for a time period",
				Parameters: json.RawMessage(`{
					"type": "object",
					"properties": {
						"period": {"type": "string", "description": "Time period: today, yesterday, this_week, last_week, this_month, last_month, or custom dates like 'from 2024-01-01 to 2024-01-15'"},
						"text": {"type": "string", "description": "Original user query"}
					},
					"required": ["period", "text"]
				}`),
			},
		},
		{
			Type: "function",
			Function: LLMFunction{
				Name:        "get_expenses",
				Description: "Get list of expenses for a time period",
				Parameters: json.RawMessage(`{
					"type": "object",
					"properties": {
						"period": {"type": "string", "description": "Time period: today, yesterday, this_week, last_week, this_month, last_month, or custom dates"},
						"text": {"type": "string", "description": "Original user query"}
					},
					"required": ["period", "text"]
				}`),
			},
		},
		{
			Type: "function",
			Function: LLMFunction{
				Name:        "delete_expense",
				Description: "Find and delete an expense the user wants to delete",
				Parameters: json.RawMessage(`{
					"type": "object",
					"properties": {
						"text": {"type": "string", "description": "What the user wants to delete, e.g., 'uber', 'the 500 pizza', 'last expense'"}
					},
					"required": ["text"]
				}`),
			},
		},
	}

	// Build messages
	messages := []LLMMessage{
		{
			Role:    "system",
			Content: json.RawMessage(`"` + escapeJSON(systemPrompt) + `"`),
		},
		{
			Role:    "user",
			Content: json.RawMessage(`"` + escapeJSON(text) + `"`),
		},
	}

	req := LLMAPIChatRequest{
		Model:       a.model,
		Messages:    messages,
		Tools:       tools,
		ToolChoice:  "auto",
		Temperature: 0.3,
		MaxTokens:   4096,
	}

	resp, err := a.sendRequest(ctx, req)
	if err != nil {
		log.Error("Process: LLM request failed",
			slog.String("error", err.Error()),
			slog.Duration("duration", time.Since(startTime)),
		)
		a.logAIInteraction(ctx, userID, "", "", time.Since(startTime).Milliseconds(), false, err.Error())
		return "", fmt.Errorf("AI request failed: %w", err)
	}

	if len(resp.Choices) == 0 {
		log.Error("Process: No choices in LLM response")
		return "", fmt.Errorf("no response from AI")
	}

	msg := resp.Choices[0].Message
	log.Debug("Process: LLM response parsed",
		slog.String("role", msg.Role),
		slog.Bool("has_tool_calls", len(msg.ToolCalls) > 0),
		slog.Int("tool_call_count", len(msg.ToolCalls)),
		slog.String("finish_reason", resp.Choices[0].FinishReason),
	)

	// Handle tool calls
	if len(msg.ToolCalls) > 0 {
		for _, tc := range msg.ToolCalls {
			log.Info("Executing tool call",
				slog.String("tool_id", tc.ID),
				slog.String("tool_name", tc.Function.Name),
				slog.String("tool_args", logger.MaskMessage(tc.Function.Arguments, 200)),
			)

			result, err := a.executeToolCall(ctx, userID, tc)
			if err != nil {
				log.Error("Tool call execution failed",
					slog.String("tool_name", tc.Function.Name),
					slog.String("error", err.Error()),
				)
				a.logAIInteraction(ctx, userID, "", tc.Function.Name, time.Since(startTime).Milliseconds(), false, err.Error())
				return "", fmt.Errorf("failed to process: %w", err)
			}
			if result != "" {
				log.Info("Tool call completed successfully",
					slog.String("tool_name", tc.Function.Name),
					slog.String("result_preview", logger.MaskMessage(result, 100)),
					slog.Duration("total_duration", time.Since(startTime)),
				)
				return result, nil
			}
		}
		// If all tool calls returned empty, fall through
		log.Info("All tool calls returned empty, returning default response")
		return "I've processed your request successfully!", nil
	}

	// No tool calls, return text response
	if msg.Content != "" {
		log.Info("Process: returning text response",
			slog.String("content_preview", logger.MaskMessage(msg.Content, 100)),
			slog.Duration("duration", time.Since(startTime)),
		)
		return msg.Content, nil
	}

	log.Error("Process: No response content from AI")
	return "", fmt.Errorf("no response content from AI")
}

// executeToolCall executes a single tool call from the LLM
func (a *Agent) executeToolCall(ctx context.Context, userID int64, tc LLMToolCall) (string, error) {
	log := a.log.With(
		slog.Int64("user_id", userID),
		slog.String("tool_id", tc.ID),
		slog.String("tool_name", tc.Function.Name),
	)

	log.Debug("Executing tool call",
		slog.String("arguments", logger.MaskMessage(tc.Function.Arguments, 300)),
	)

	switch tc.Function.Name {
	case "parse_expense":
		return a.handleParseExpense(ctx, userID, tc.Function.Arguments)
	case "get_spending_summary":
		return a.handleSpendingSummary(ctx, userID, tc.Function.Arguments)
	case "get_expenses":
		return a.handleGetExpenses(ctx, userID, tc.Function.Arguments)
	case "delete_expense":
		return a.handleDeleteExpense(ctx, userID, tc.Function.Arguments)
	default:
		log.Error("Unknown tool call", slog.String("tool_name", tc.Function.Name))
		return "", fmt.Errorf("unknown tool: %s", tc.Function.Name)
	}
}

// handleParseExpense handles the parse_expense tool call
func (a *Agent) handleParseExpense(ctx context.Context, userID int64, argsStr string) (string, error) {
	startTime := time.Now()
	log := a.log.With(slog.Int64("user_id", userID))

	log.Info("handleParseExpense: starting",
		slog.String("args", logger.MaskMessage(argsStr, 200)),
	)

	var args struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(argsStr), &args); err != nil {
		log.Error("handleParseExpense: invalid arguments",
			slog.String("error", err.Error()),
			slog.String("raw_args", logger.MaskMessage(argsStr, 200)),
		)
		return "", fmt.Errorf("invalid arguments: %w", err)
	}

	log.Debug("handleParseExpense: parsed arguments", slog.String("text", args.Text))

	// Call LLM to parse the expense text
	today := time.Now().Format("2006-01-02")

	messages := []LLMMessage{
		{
			Role:    "system",
			Content: json.RawMessage(`"You are an expense parser. Extract expense details from the user's text. Today is ` + today + `. Return ONLY a JSON object in this exact format: {\"amount\": 12.50, \"product\": \"coffee\", \"currency\": \"USD\", \"category\": \"Food\"}. Categories: Food, Transport, Shopping, Bills, Entertainment, Health, Other. If currency is not specified, use USD."`),
		},
		{
			Role:    "user",
			Content: json.RawMessage(`"` + escapeJSON(args.Text) + `"`),
		},
	}

	req := LLMAPIChatRequest{
		Model:       a.model,
		Messages:    messages,
		Temperature: 0.1,
		MaxTokens:   3000,
	}

	log.Debug("handleParseExpense: sending LLM request for parsing")
	resp, err := a.sendRequest(ctx, req)
	if err != nil {
		log.Error("handleParseExpense: LLM request failed",
			slog.String("error", err.Error()),
			slog.Duration("duration", time.Since(startTime)),
		)
		a.logAIInteraction(ctx, userID, args.Text, "", time.Since(startTime).Milliseconds(), false, err.Error())
		return "", err
	}

	if len(resp.Choices) == 0 {
		log.Error("handleParseExpense: no choices in response")
		return "", fmt.Errorf("no response from AI")
	}

	content := resp.Choices[0].Message.Content
	if content == "" {
		log.Error("handleParseExpense: empty response content")
		return "", fmt.Errorf("empty response from AI")
	}

	log.Debug("handleParseExpense: LLM response received",
		slog.String("content_preview", logger.MaskMessage(content, 200)),
	)

	// Try to extract JSON from the response
	jsonStr := extractJSON(content)
	if jsonStr == "" {
		log.Error("handleParseExpense: could not extract JSON from response",
			slog.String("raw_content", logger.MaskMessage(content, 500)),
		)
		return "", fmt.Errorf("could not parse expense")
	}

	log.Debug("handleParseExpense: extracted JSON", slog.String("json", jsonStr))

	var expense struct {
		Amount   float64 `json:"amount"`
		Product  string  `json:"product"`
		Currency string  `json:"currency"`
		Category string  `json:"category"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &expense); err != nil {
		log.Error("handleParseExpense: failed to parse expense JSON",
			slog.String("error", err.Error()),
			slog.String("json", jsonStr),
		)
		return "", fmt.Errorf("could not parse expense: %w", err)
	}

	if expense.Currency == "" {
		expense.Currency = "USD"
	}

	log.Info("handleParseExpense: parsed expense details",
		slog.Float64("amount", expense.Amount),
		slog.String("product", expense.Product),
		slog.String("currency", expense.Currency),
		slog.String("category", expense.Category),
	)

	// Save to database
	dbExpense := &models.Expense{
		UserID:      userID,
		Amount:      expense.Amount,
		Currency:    expense.Currency,
		ProductName: expense.Product,
		Category:    expense.Category,
	}
	if err := a.db.CreateExpense(ctx, dbExpense); err != nil {
		log.Error("handleParseExpense: failed to save expense to DB",
			slog.String("error", err.Error()),
		)
		a.logAIInteraction(ctx, userID, args.Text, "", time.Since(startTime).Milliseconds(), false, err.Error())
		return "", fmt.Errorf("failed to save expense: %w", err)
	}

	a.logAIInteraction(ctx, userID, args.Text, expense.Category, time.Since(startTime).Milliseconds(), true, "")
	log.Info("handleParseExpense: expense saved successfully",
		slog.Duration("total_duration", time.Since(startTime)),
	)
	return fmt.Sprintf("✅ Saved: %.2f %s on %s (%s)", expense.Amount, expense.Currency, expense.Product, expense.Category), nil
}

// handleSpendingSummary handles the get_spending_summary tool call
func (a *Agent) handleSpendingSummary(ctx context.Context, userID int64, argsStr string) (string, error) {
	log := a.log.With(slog.Int64("user_id", userID))
	log.Debug("handleSpendingSummary: starting",
		slog.String("args", logger.MaskMessage(argsStr, 200)),
	)

	var args struct {
		Period string `json:"period"`
		Text   string `json:"text"`
	}
	if err := json.Unmarshal([]byte(argsStr), &args); err != nil {
		log.Error("handleSpendingSummary: invalid arguments",
			slog.String("error", err.Error()),
		)
		return "", fmt.Errorf("invalid arguments: %w", err)
	}

	log.Debug("handleSpendingSummary: parsed args",
		slog.String("period", args.Period),
		slog.String("text", args.Text),
	)

	start, end := parseTimeRange(args.Period)

	log.Debug("handleSpendingSummary: querying DB",
		slog.Time("start", start),
		slog.Time("end", end),
	)

	summary, err := a.db.GetSpendingSummary(ctx, userID, start, end)
	if err != nil {
		log.Error("handleSpendingSummary: DB query failed",
			slog.String("error", err.Error()),
		)
		return "", fmt.Errorf("failed to get summary: %w", err)
	}

	if summary.ExpenseCount == 0 {
		log.Info("handleSpendingSummary: no expenses found")
		return "📊 No expenses found in this period.", nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("📊 *Spending Summary*\n"))
	sb.WriteString(fmt.Sprintf("📅 %s to %s\n\n", start.Format("Jan 02"), end.Format("Jan 02")))
	sb.WriteString(fmt.Sprintf("💰 Total: $%.2f\n", summary.Total))
	sb.WriteString(fmt.Sprintf("📦 Transactions: %d\n\n", summary.ExpenseCount))

	if len(summary.ByCategory) > 0 {
		sb.WriteString("*By Category:*\n")
		for category, amount := range summary.ByCategory {
			percentage := (amount / summary.Total) * 100
			sb.WriteString(fmt.Sprintf("📈 %s: $%.2f (%.1f%%)\n", category, amount, percentage))
		}
	}

	log.Info("handleSpendingSummary: completed",
		slog.Float64("total", summary.Total),
		slog.Int("count", summary.ExpenseCount),
		slog.Int("categories", len(summary.ByCategory)),
	)

	return sb.String(), nil
}

// handleGetExpenses handles the get_expenses tool call
func (a *Agent) handleGetExpenses(ctx context.Context, userID int64, argsStr string) (string, error) {
	log := a.log.With(slog.Int64("user_id", userID))
	log.Debug("handleGetExpenses: starting",
		slog.String("args", logger.MaskMessage(argsStr, 200)),
	)

	var args struct {
		Period string `json:"period"`
		Text   string `json:"text"`
	}
	if err := json.Unmarshal([]byte(argsStr), &args); err != nil {
		log.Error("handleGetExpenses: invalid arguments",
			slog.String("error", err.Error()),
		)
		return "", fmt.Errorf("invalid arguments: %w", err)
	}

	start, end := parseTimeRange(args.Period)

	expenses, err := a.db.GetExpensesByUserIDAndDateRange(ctx, userID, start, end)
	if err != nil {
		log.Error("handleGetExpenses: DB query failed",
			slog.String("error", err.Error()),
		)
		return "", fmt.Errorf("failed to get expenses: %w", err)
	}

	if len(expenses) == 0 {
		log.Info("handleGetExpenses: no expenses found")
		return "📭 No expenses found in this period.", nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("📋 *Expenses*\n"))
	sb.WriteString(fmt.Sprintf("📅 %s to %s\n\n", start.Format("Jan 02"), end.Format("Jan 02")))

	var total float64
	for i, exp := range expenses {
		if i >= 20 {
			sb.WriteString(fmt.Sprintf("\n... and %d more", len(expenses)-20))
			break
		}
		sb.WriteString(fmt.Sprintf("%d. 💸 $%.2f - %s (%s) - %s\n",
			i+1, exp.Amount, exp.ProductName, exp.Category,
			exp.CreatedAt.Format("Jan 02, 15:04")))
		total += exp.Amount
	}

	sb.WriteString(fmt.Sprintf("\n💰 Total: $%.2f", total))

	log.Info("handleGetExpenses: completed",
		slog.Int("returned", len(expenses)),
		slog.Float64("total", total),
	)

	return sb.String(), nil
}

// handleDeleteExpense handles the delete_expense tool call
func (a *Agent) handleDeleteExpense(ctx context.Context, userID int64, argsStr string) (string, error) {
	log := a.log.With(slog.Int64("user_id", userID))
	log.Debug("handleDeleteExpense: starting",
		slog.String("args", logger.MaskMessage(argsStr, 200)),
	)

	var args struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(argsStr), &args); err != nil {
		log.Error("handleDeleteExpense: invalid arguments",
			slog.String("error", err.Error()),
		)
		return "", fmt.Errorf("invalid arguments: %w", err)
	}

	log.Debug("handleDeleteExpense: searching for", slog.String("text", args.Text))

	// Get recent expenses to find matches
	expenses, err := a.db.GetExpensesByUserID(ctx, userID, 50)
	if err != nil {
		log.Error("handleDeleteExpense: failed to get expenses",
			slog.String("error", err.Error()),
		)
		return "", fmt.Errorf("failed to get expenses: %w", err)
	}

	if len(expenses) == 0 {
		log.Info("handleDeleteExpense: no expenses to delete")
		return "No expenses found to delete.", nil
	}

	log.Debug("handleDeleteExpense: got expenses for matching",
		slog.Int("count", len(expenses)),
	)

	// Use LLM to find matching expense
	today := time.Now().Format("2006-01-02")

	var expenseList strings.Builder
	for i, exp := range expenses {
		expenseList.WriteString(fmt.Sprintf("%d|%s|%.2f|%s|%s|%s|%s\n",
			i+1, exp.ID.Hex(), exp.Amount, exp.Currency, exp.Category, exp.ProductName,
			exp.CreatedAt.Format("2006-01-02")))
	}

	// Build system prompt as a proper Go string, then escape for JSON
	systemPrompt := "You help delete expenses. User says: " + args.Text + ". Today is " + today + ".\n\n" +
		"Here are the user's expenses (index|id|amount|currency|category|product|date):\n" +
		expenseList.String() + "\n\n" +
		"Return ONLY matching expenses as:\n" +
		"DELETE_CANDIDATES:\n" +
		"PRODUCT: productname\n" +
		"1|id|amount|currency|category|product|date\n" +
		"2|id|amount|currency|category|product|date\n\n" +
		"If exactly one expense matches, return it directly for deletion.\n" +
		"If user said something general like 'delete uber' or 'delete the 500 coffee', find ALL matching expenses and return them as candidates.\n" +
		"The user will confirm which one to delete."

	messages := []LLMMessage{
		{
			Role:    "system",
			Content: json.RawMessage(`"` + escapeJSON(systemPrompt) + `"`),
		},
		{
			Role:    "user",
			Content: json.RawMessage(`"Delete ` + escapeJSON(args.Text) + `"`),
		},
	}

	req := LLMAPIChatRequest{
		Model:       a.model,
		Messages:    messages,
		Temperature: 0.1,
		MaxTokens:   1000,
	}

	log.Debug("handleDeleteExpense: sending LLM request for matching")
	resp, err := a.sendRequest(ctx, req)
	if err != nil {
		log.Error("handleDeleteExpense: LLM request failed",
			slog.String("error", err.Error()),
		)
		return "", fmt.Errorf("delete search failed: %w", err)
	}

	if len(resp.Choices) == 0 {
		log.Error("handleDeleteExpense: no choices in response")
		return "", fmt.Errorf("no response from AI")
	}

	result := resp.Choices[0].Message.Content
	log.Info("handleDeleteExpense: completed",
		slog.String("result_preview", logger.MaskMessage(result, 200)),
	)

	return result, nil
}

// DeleteExpenseByID deletes an expense by its ID
func (a *Agent) DeleteExpenseByID(ctx context.Context, userID int64, expenseID string) (bool, error) {
	log := a.log.With(slog.Int64("user_id", userID))
	log.Info("DeleteExpenseByID: deleting",
		slog.String("expense_id", expenseID),
	)
	err := a.db.DeleteExpense(ctx, userID, expenseID)
	if err != nil {
		log.Error("DeleteExpenseByID: failed",
			slog.String("expense_id", expenseID),
			slog.String("error", err.Error()),
		)
		return false, err
	}
	log.Info("DeleteExpenseByID: deleted successfully",
		slog.String("expense_id", expenseID),
	)
	return true, nil
}

// ProcessImage processes a receipt image URL and extracts expenses
func (a *Agent) ProcessImage(ctx context.Context, userID int64, imageURL, caption, timezone string) ([]models.Expense, error) {
	startTime := time.Now()
	log := a.log.With(slog.Int64("user_id", userID))

	log.Info("ProcessImage: starting",
		slog.String("image_url", imageURL),
		slog.String("caption", caption),
		slog.String("timezone", timezone),
	)

	// Build the prompt text for receipt extraction
	promptText := "You are a receipt parser. Extract ONLY individual line items as a JSON array.\n"
	promptText += "Return ONLY the JSON array — no explanation, no description.\n\n"
	promptText += "Format: [{\"amount\": 12.50, \"product_name\": \"item name\", \"currency\": \"AED\", \"category\": \"Food\"}]\n\n"
	promptText += "Rules:\n"
	promptText += "- Extract EVERY line item separately with its own price\n"
	promptText += "- Include sub-items/modifiers as separate entries\n"
	promptText += "- Use the currency shown on the receipt\n"
	promptText += "- Categories: Food, Transport, Shopping, Bills, Entertainment, Health, Other\n"
	promptText += "- NO totals, NO tax lines, NO summary lines\n"
	promptText += `- If image unclear: return {"error": "unclear image"}`

	if caption != "" {
		promptText += "\n\nUser note: " + caption
	}

	// Build the vision content with the image URL
	textPart := map[string]interface{}{
		"type": "text",
		"text": promptText,
	}

	imagePart := map[string]interface{}{
		"type": "image_url",
		"image_url": map[string]string{
			"url": imageURL,
		},
	}

	visionContent := []interface{}{textPart, imagePart}

	contentJSON, err := json.Marshal(visionContent)
	if err != nil {
		log.Error("ProcessImage: failed to marshal vision content",
			slog.String("error", err.Error()),
		)
		return nil, fmt.Errorf("failed to marshal content: %w", err)
	}

	messages := []LLMMessage{
		{
			Role:    "user",
			Content: contentJSON,
		},
	}

	req := LLMAPIChatRequest{
		Model:       a.model,
		Messages:    messages,
		Temperature: 0.3,
		MaxTokens:   32768,
	}

	log.Debug("ProcessImage: sending vision LLM request")
	resp, err := a.sendRequest(ctx, req)
	if err != nil {
		log.Error("ProcessImage: LLM request failed",
			slog.String("error", err.Error()),
			slog.Duration("duration", time.Since(startTime)),
		)
		a.logAIInteraction(ctx, userID, "receipt", "", time.Since(startTime).Milliseconds(), false, err.Error())
		return nil, fmt.Errorf("vision API error: %w", err)
	}

	if len(resp.Choices) == 0 {
		log.Error("ProcessImage: no choices in response")
		return nil, fmt.Errorf("no response from vision API")
	}

	visionResponse := resp.Choices[0].Message.Content
	
	// Check for reasoning content (some models output reasoning separately)
	reasoningContent := resp.Choices[0].Message.ReasoningContent
	if visionResponse == "" && reasoningContent != "" {
		log.Warn("ProcessImage: content empty but reasoning_content present",
			slog.Int("reasoning_length", len(reasoningContent)),
			slog.String("reasoning_preview", logger.MaskMessage(reasoningContent, 500)),
		)
		visionResponse = reasoningContent
	}
	
	if visionResponse == "" {
		// Log full response details and dump raw response for debugging
		toolCallCount := len(resp.Choices[0].Message.ToolCalls)
		log.Error("ProcessImage: empty response content from vision API",
			slog.String("finish_reason", resp.Choices[0].FinishReason),
			slog.Int("completion_tokens", resp.Usage.CompletionTokens),
			slog.Int("prompt_tokens", resp.Usage.PromptTokens),
			slog.Int("tool_calls", toolCallCount),
		)
		// Dump raw response to file for debugging
		debugFile := fmt.Sprintf("/tmp/vision-debug-%d.json", time.Now().Unix())
		if len(resp.Choices) > 0 {
			rawJSON, _ := json.MarshalIndent(resp.Choices[0], "", "  ")
			os.WriteFile(debugFile, rawJSON, 0644)
			log.Error("ProcessImage: dumped raw response to file",
				slog.String("debug_file", debugFile),
			)
		}
		if toolCallCount > 0 {
			for i, tc := range resp.Choices[0].Message.ToolCalls {
				log.Error("ProcessImage: tool call found",
					slog.Int("index", i),
					slog.String("function", tc.Function.Name),
					slog.String("arguments", logger.MaskMessage(tc.Function.Arguments, 500)),
				)
			}
		}
		return nil, fmt.Errorf("empty response from vision API")
	}

	log.Debug("ProcessImage: vision response received",
		slog.String("response_preview", logger.MaskMessage(visionResponse, 500)),
	)

	// Try to extract JSON from the response
	jsonStr := extractJSON(visionResponse)
	if jsonStr == "" {
		log.Error("ProcessImage: could not extract JSON",
			slog.String("raw_response", logger.MaskMessage(visionResponse, 1000)),
		)
		return nil, fmt.Errorf("could not parse vision response: %s", visionResponse)
	}

	// Check if it's an error response
	var errResp struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &errResp); err == nil && errResp.Error != "" {
		log.Warn("ProcessImage: vision returned error in response",
			slog.String("error", errResp.Error),
		)
		return nil, fmt.Errorf("vision could not read receipt: %s", errResp.Error)
	}

	// Parse expenses
	var expenses []models.Expense
	if err := json.Unmarshal([]byte(jsonStr), &expenses); err != nil {
		log.Error("ProcessImage: failed to parse expenses JSON",
			slog.String("error", err.Error()),
			slog.String("json", logger.MaskMessage(jsonStr, 500)),
		)
		return nil, fmt.Errorf("could not parse expenses: %w (json: %s)", err, jsonStr)
	}

	a.logAIInteraction(ctx, userID, "receipt", "receipt_processing", time.Since(startTime).Milliseconds(), true, "")
	log.Info("ProcessImage: extracted expenses",
		slog.Int("count", len(expenses)),
		slog.Duration("duration", time.Since(startTime)),
	)

	for i, exp := range expenses {
		log.Debug("ProcessImage: extracted item",
			slog.Int("index", i),
			slog.Float64("amount", exp.Amount),
			slog.String("product", exp.ProductName),
			slog.String("currency", exp.Currency),
			slog.String("category", exp.Category),
		)
	}

	return expenses, nil
}

// AnalyzeSpending analyzes spending data and returns recommendations
func (a *Agent) AnalyzeSpending(ctx context.Context, userID int64, analysis *models.SpendingAnalysis) (string, error) {
	startTime := time.Now()
	log := a.log.With(slog.Int64("user_id", userID))

	log.Info("AnalyzeSpending: starting",
		slog.Int("total_transactions", analysis.TotalTransactions),
		slog.Float64("total_spent", analysis.TotalSpent),
	)

	analysisJSON, _ := json.MarshalIndent(analysis, "", "  ")

	systemPrompt := `You are a financial advisor. Analyze the user's spending data and provide:
1. A brief overview of their spending habits
2. Top spending categories and whether they seem reasonable
3. Specific, actionable savings recommendations
4. Any patterns you notice (e.g., frequent small purchases, large one-time expenses)

Be specific with numbers and percentages. Format with markdown for readability.`

	messages := []LLMMessage{
		{
			Role:    "system",
			Content: json.RawMessage(`"` + escapeJSON(systemPrompt) + `"`),
		},
		{
			Role:    "user",
			Content: json.RawMessage(`"Here is my spending data:\n` + escapeJSON(string(analysisJSON)) + `"`),
		},
	}

	req := LLMAPIChatRequest{
		Model:       a.model,
		Messages:    messages,
		Temperature: 0.5,
		MaxTokens:   8192,
	}

	log.Debug("AnalyzeSpending: sending LLM request")
	resp, err := a.sendRequest(ctx, req)
	if err != nil {
		log.Error("AnalyzeSpending: LLM request failed",
			slog.String("error", err.Error()),
			slog.Duration("duration", time.Since(startTime)),
		)
		a.logAIInteraction(ctx, userID, "analysis", "", time.Since(startTime).Milliseconds(), false, err.Error())
		return "", fmt.Errorf("analysis failed: %w", err)
	}

	if len(resp.Choices) == 0 || resp.Choices[0].Message.Content == "" {
		finishReason := "no_choices"
		if len(resp.Choices) > 0 {
			finishReason = resp.Choices[0].FinishReason
		}
		log.Error("AnalyzeSpending: empty response",
			slog.String("finish_reason", finishReason),
		)
		return "", fmt.Errorf("AI returned empty response (finish_reason: %s, likely token truncation)", finishReason)
	}

	a.logAIInteraction(ctx, userID, "analysis", "analysis", time.Since(startTime).Milliseconds(), true, "")
	log.Info("AnalyzeSpending: completed",
		slog.Int("response_length", len(resp.Choices[0].Message.Content)),
		slog.Duration("duration", time.Since(startTime)),
	)

	return resp.Choices[0].Message.Content, nil
}

// extractJSON extracts a JSON object or array from a string
func extractJSON(s string) string {
	// Try to find a JSON array first
	start := strings.Index(s, "[")
	if start != -1 {
		depth := 0
		for i := start; i < len(s); i++ {
			switch s[i] {
			case '[':
				depth++
			case ']':
				depth--
				if depth == 0 {
					return s[start : i+1]
				}
			}
		}
	}

	// Try to find a JSON object
	start = strings.Index(s, "{")
	if start != -1 {
		depth := 0
		for i := start; i < len(s); i++ {
			switch s[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return s[start : i+1]
				}
			}
		}
	}

	return ""
}

// escapeJSON escapes a string for use in JSON
func escapeJSON(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")
	s = strings.ReplaceAll(s, "\n", "\\n")
	s = strings.ReplaceAll(s, "\r", "\\r")
	s = strings.ReplaceAll(s, "\t", "\\t")
	return s
}

// parseTimeRange parses a time period string into start and end times
func parseTimeRange(period string) (time.Time, time.Time) {
	now := time.Now()
	loc := now.Location()

	switch strings.ToLower(strings.TrimSpace(period)) {
	case "today":
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		return start, start.AddDate(0, 0, 1).Add(-time.Second)

	case "yesterday":
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -1)
		return start, start.AddDate(0, 0, 1).Add(-time.Second)

	case "this_week", "this week":
		weekday := now.Weekday()
		if weekday == 0 {
			weekday = 7
		}
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -int(weekday-1))
		end := start.AddDate(0, 0, 7).Add(-time.Second)
		// Don't go past today
		todayEnd := time.Date(now.Year(), now.Month(), now.Day(), 23, 59, 59, 0, loc)
		if end.After(todayEnd) {
			end = todayEnd
		}
		return start, end

	case "last_week", "last week":
		weekday := now.Weekday()
		if weekday == 0 {
			weekday = 7
		}
		thisWeekStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -int(weekday-1))
		start := thisWeekStart.AddDate(0, 0, -7)
		end := thisWeekStart.Add(-time.Second)
		return start, end

	case "this_month", "this month":
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
		nextMonth := start.AddDate(0, 1, 0)
		return start, nextMonth.Add(-time.Second)

	case "last_month", "last month":
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, -1, 0)
		end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc).Add(-time.Second)
		return start, end

	default:
		// Try to parse as custom date range: "from YYYY-MM-DD to YYYY-MM-DD"
		re := regexp.MustCompile(`from\s+(\d{4}-\d{2}-\d{2})\s+to\s+(\d{4}-\d{2}-\d{2})`)
		matches := re.FindStringSubmatch(period)
		if len(matches) == 3 {
			start, err1 := time.Parse("2006-01-02", matches[1])
			end, err2 := time.Parse("2006-01-02", matches[2])
			if err1 == nil && err2 == nil {
				return start, end.AddDate(0, 0, 1).Add(-time.Second)
			}
		}

		// Default: this month
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
		nextMonth := start.AddDate(0, 1, 0)
		return start, nextMonth.Add(-time.Second)
	}
}
