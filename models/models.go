package models

import (
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

// User represents a registered Telegram user
type User struct {
	ID           primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	UserID       int64              `bson:"user_id" json:"user_id"`
	ChatID       int64              `bson:"chat_id" json:"chat_id"`
	Username     string             `bson:"username,omitempty" json:"username,omitempty"`
	FirstName    string             `bson:"first_name,omitempty" json:"first_name,omitempty"`
	LastName     string             `bson:"last_name,omitempty" json:"last_name,omitempty"`
	LanguageCode string             `bson:"language_code,omitempty" json:"language_code,omitempty"`
	IsRegistered bool               `bson:"is_registered" json:"is_registered"`
	CreatedAt    time.Time          `bson:"created_at" json:"created_at"`
	UpdatedAt    time.Time          `bson:"updated_at" json:"updated_at"`
}

// Expense represents a user's expense entry
type Expense struct {
	ID          primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	UserID      int64              `bson:"user_id" json:"user_id"`
	Amount      float64            `bson:"amount" json:"amount"`
	Currency    string             `bson:"currency" json:"currency"`
	ProductName string             `bson:"product_name" json:"product_name"`
	Category    string             `bson:"category" json:"category"`
	Notes       string             `bson:"notes,omitempty" json:"notes,omitempty"`
	CreatedAt   time.Time          `bson:"created_at" json:"created_at"`
	UpdatedAt   time.Time          `bson:"updated_at" json:"updated_at"`
}

// CategoryCache stores AI categorization results for caching
type CategoryCache struct {
	ID         primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	ProductName string            `bson:"product_name" json:"product_name"`
	Category    string             `bson:"category" json:"category"`
	Confidence  float64            `bson:"confidence,omitempty" json:"confidence,omitempty"`
	CreatedAt   time.Time          `bson:"created_at" json:"created_at"`
	UpdatedAt   time.Time          `bson:"updated_at" json:"updated_at"`
}

// Settings stores user preferences
type Settings struct {
	ID              primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	UserID          int64              `bson:"user_id" json:"user_id"`
	DefaultCurrency string             `bson:"default_currency" json:"default_currency"`
	Timezone        string             `bson:"timezone" json:"timezone"`
	CreatedAt       time.Time          `bson:"created_at" json:"created_at"`
	UpdatedAt       time.Time          `bson:"updated_at" json:"updated_at"`
}

// AIInteraction logs each AI categorization request
type AIInteraction struct {
	ID             primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	UserID         int64              `bson:"user_id" json:"user_id"`
	ProductName    string             `bson:"product_name" json:"product_name"`
	Category       string             `bson:"category" json:"category"`
	PromptUsed     string             `bson:"prompt_used" json:"prompt_used"`
	ResponseTimeMs int64              `bson:"response_time_ms" json:"response_time_ms"`
	Success        bool               `bson:"success" json:"success"`
	ErrorMessage   string             `bson:"error_message,omitempty" json:"error_message,omitempty"`
	CreatedAt      time.Time          `bson:"created_at" json:"created_at"`
}

// CategoryBreakdown stores category counts (dynamic map for flexible categories)
type CategoryBreakdown map[string]int

// AIUsageStats stores aggregated AI usage per user per period
type AIUsageStats struct {
	ID                      primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	UserID                  int64              `bson:"user_id" json:"user_id"`
	PeriodType              string             `bson:"period_type" json:"period_type"` // "daily", "weekly", "monthly"
	PeriodStart             time.Time          `bson:"period_start" json:"period_start"`
	PeriodEnd               time.Time          `bson:"period_end" json:"period_end"`
	TotalInteractions       int                `bson:"total_interactions" json:"total_interactions"`
	SuccessfulInteractions  int                `bson:"successful_interactions" json:"successful_interactions"`
	FailedInteractions      int                `bson:"failed_interactions" json:"failed_interactions"`
	AvgResponseTimeMs       float64            `bson:"avg_response_time_ms" json:"avg_response_time_ms"`
	CategoryBreakdown       CategoryBreakdown  `bson:"category_breakdown" json:"category_breakdown"`
	CreatedAt               time.Time          `bson:"created_at" json:"created_at"`
	UpdatedAt               time.Time          `bson:"updated_at" json:"updated_at"`
}

// SpendingSummary stores aggregated spending for a period
type SpendingSummary struct {
	Total        float64           `json:"total"`
	ByCategory  map[string]float64 `json:"by_category"`
	CountByCategory map[string]int `json:"count_by_category"`
	ExpenseCount int               `json:"expense_count"`
	StartDate    time.Time         `json:"start_date"`
	EndDate      time.Time         `json:"end_date"`
}

// ParsedExpense represents parsed expense data from natural text
type ParsedExpense struct {
	Amount      float64 `json:"amount"`
	Currency    string  `json:"currency"`
	ProductName string  `json:"product_name"`
	Notes       string  `json:"notes"`
}

// MerchantStat holds aggregated data for a single merchant/product
type MerchantStat struct {
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
	Count  int     `json:"count"`
}

// CategoryStat holds aggregated data for a category
type CategoryStat struct {
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
	Count  int     `json:"count"`
}

// MonthStat holds monthly aggregated data
type MonthStat struct {
	Month  string  `json:"month"`
	Amount float64 `json:"amount"`
	Count  int     `json:"count"`
}

// DayOfWeekStat holds day-of-week aggregated data
type DayOfWeekStat struct {
	Day    string  `json:"day"`
	Amount float64 `json:"amount"`
	Count  int     `json:"count"`
}

// SpendingAnalysis holds comprehensive spending statistics for AI analysis
type SpendingAnalysis struct {
	TotalTransactions int              `json:"total_transactions"`
	TotalSpent        float64          `json:"total_spent"`
	AvgTransaction    float64          `json:"avg_transaction"`
	Categories        []CategoryStat   `json:"categories"`
	TopMerchants      []MerchantStat   `json:"top_merchants"`
	RepeatPurchases   []MerchantStat   `json:"repeat_purchases"`
	MonthlyTrends     []MonthStat      `json:"monthly_trends"`
	DayOfWeek         []DayOfWeekStat  `json:"day_of_week"`
	MicroSpending     struct {
		Count  int     `json:"count"`
		Amount float64 `json:"amount"`
	} `json:"micro_spending"`
	LargePurchases struct {
		Count  int     `json:"count"`
		Amount float64 `json:"amount"`
	} `json:"large_purchases"`
	DateRange struct {
		FirstExpense string `json:"first_expense"`
		LastExpense  string `json:"last_expense"`
	} `json:"date_range"`
}