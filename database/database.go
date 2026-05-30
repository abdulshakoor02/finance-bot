package database

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/abdulshakoor/finance-bot/logger"
	"github.com/abdulshakoor/finance-bot/models"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// DB holds the MongoDB client and database reference
type DB struct {
	Client   *mongo.Client
	Database *mongo.Database
	log      *slog.Logger
}

// New creates a new database connection
func New(uri, dbName string) (*DB, error) {
	log := logger.WithComponent("database")
	log.Info("Connecting to MongoDB",
		slog.String("database", dbName),
		slog.String("uri_masked", logger.MaskToken(uri)),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	clientOpts := options.Client().
		ApplyURI(uri).
		SetMaxPoolSize(100).
		SetMinPoolSize(10)

	client, err := mongo.Connect(ctx, clientOpts)
	if err != nil {
		log.Error("MongoDB connection failed", slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to connect to MongoDB: %w", err)
	}

	// Ping the database to verify connection
	if err := client.Ping(ctx, nil); err != nil {
		log.Error("MongoDB ping failed", slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to ping MongoDB: %w", err)
	}

	db := client.Database(dbName)
	log.Info("MongoDB connected successfully",
		slog.String("database", dbName),
	)

	return &DB{
		Client:   client,
		Database: db,
		log:      log,
	}, nil
}

// Close closes the database connection
func (db *DB) Close() error {
	db.log.Info("Closing MongoDB connection")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return db.Client.Disconnect(ctx)
}

// Collections
func (db *DB) Users() *mongo.Collection {
	return db.Database.Collection("users")
}

func (db *DB) Expenses() *mongo.Collection {
	return db.Database.Collection("expenses")
}

func (db *DB) CategoryCache() *mongo.Collection {
	return db.Database.Collection("category_cache")
}

func (db *DB) Settings() *mongo.Collection {
	return db.Database.Collection("settings")
}

func (db *DB) AIInteractions() *mongo.Collection {
	return db.Database.Collection("ai_interactions")
}

func (db *DB) AIUsageStats() *mongo.Collection {
	return db.Database.Collection("ai_usage_stats")
}

// User Operations

// CreateUser creates a new user
func (db *DB) CreateUser(ctx context.Context, user *models.User) error {
	user.CreatedAt = time.Now()
	user.UpdatedAt = time.Now()
	db.log.Debug("Creating user",
		slog.Int64("user_id", user.UserID),
		slog.String("username", user.Username),
	)
	_, err := db.Users().InsertOne(ctx, user)
	if err != nil {
		db.log.Error("Failed to create user",
			slog.Int64("user_id", user.UserID),
			slog.String("error", err.Error()),
		)
	} else {
		db.log.Info("User created",
			slog.Int64("user_id", user.UserID),
			slog.String("username", user.Username),
		)
	}
	return err
}

// GetUserByUserID retrieves a user by Telegram user ID
func (db *DB) GetUserByUserID(ctx context.Context, userID int64) (*models.User, error) {
	db.log.Debug("Getting user by ID", slog.Int64("user_id", userID))
	var user models.User
	err := db.Users().FindOne(ctx, bson.M{"user_id": userID}).Decode(&user)
	if err == mongo.ErrNoDocuments {
		db.log.Debug("User not found", slog.Int64("user_id", userID))
		return nil, nil
	}
	if err != nil {
		db.log.Error("Failed to get user",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		return nil, err
	}
	db.log.Debug("User found",
		slog.Int64("user_id", userID),
		slog.Bool("registered", user.IsRegistered),
	)
	return &user, err
}

// UpdateUser updates a user
func (db *DB) UpdateUser(ctx context.Context, user *models.User) error {
	user.UpdatedAt = time.Now()
	db.log.Debug("Updating user", slog.Int64("user_id", user.UserID))
	_, err := db.Users().UpdateOne(ctx, bson.M{"user_id": user.UserID}, bson.M{
		"$set": user,
	})
	if err != nil {
		db.log.Error("Failed to update user",
			slog.Int64("user_id", user.UserID),
			slog.String("error", err.Error()),
		)
	}
	return err
}

// Expense Operations

// CreateExpense creates a new expense
func (db *DB) CreateExpense(ctx context.Context, expense *models.Expense) error {
	expense.CreatedAt = time.Now()
	expense.UpdatedAt = time.Now()
	if expense.Currency == "" {
		expense.Currency = "USD"
	}
	db.log.Debug("Creating expense",
		slog.Int64("user_id", expense.UserID),
		slog.Float64("amount", expense.Amount),
		slog.String("currency", expense.Currency),
		slog.String("product", expense.ProductName),
		slog.String("category", expense.Category),
	)
	_, err := db.Expenses().InsertOne(ctx, expense)
	if err != nil {
		db.log.Error("Failed to create expense",
			slog.Int64("user_id", expense.UserID),
			slog.String("product", expense.ProductName),
			slog.String("error", err.Error()),
		)
	} else {
		db.log.Info("Expense created",
			slog.Int64("user_id", expense.UserID),
			slog.Float64("amount", expense.Amount),
			slog.String("product", expense.ProductName),
			slog.String("category", expense.Category),
		)
	}
	return err
}

// GetExpensesByUserID retrieves expenses for a user
func (db *DB) GetExpensesByUserID(ctx context.Context, userID int64, limit int64) ([]models.Expense, error) {
	db.log.Debug("Getting expenses for user",
		slog.Int64("user_id", userID),
		slog.Int64("limit", limit),
	)
	opts := options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}).SetLimit(limit)
	cursor, err := db.Expenses().Find(ctx, bson.M{"user_id": userID}, opts)
	if err != nil {
		db.log.Error("Failed to get expenses",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		return nil, err
	}
	defer cursor.Close(ctx)

	var expenses []models.Expense
	if err := cursor.All(ctx, &expenses); err != nil {
		db.log.Error("Failed to decode expenses", slog.String("error", err.Error()))
		return nil, err
	}
	db.log.Debug("Expenses retrieved",
		slog.Int64("user_id", userID),
		slog.Int("count", len(expenses)),
	)
	return expenses, nil
}

// GetExpensesByUserIDAndDateRange retrieves expenses for a user within a date range
func (db *DB) GetExpensesByUserIDAndDateRange(ctx context.Context, userID int64, start, end time.Time) ([]models.Expense, error) {
	db.log.Debug("Getting expenses by date range",
		slog.Int64("user_id", userID),
		slog.Time("start", start),
		slog.Time("end", end),
	)
	filter := bson.M{
		"user_id": userID,
		"created_at": bson.M{
			"$gte": start,
			"$lte": end,
		},
	}
	opts := options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}})
	cursor, err := db.Expenses().Find(ctx, filter, opts)
	if err != nil {
		db.log.Error("Failed to get expenses by date range",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		return nil, err
	}
	defer cursor.Close(ctx)

	var expenses []models.Expense
	if err := cursor.All(ctx, &expenses); err != nil {
		db.log.Error("Failed to decode expenses", slog.String("error", err.Error()))
		return nil, err
	}
	db.log.Debug("Expenses retrieved by date range",
		slog.Int64("user_id", userID),
		slog.Int("count", len(expenses)),
	)
	return expenses, nil
}

// DeleteExpense deletes an expense by ID
func (db *DB) DeleteExpense(ctx context.Context, userID int64, expenseID string) error {
	db.log.Info("Deleting expense",
		slog.Int64("user_id", userID),
		slog.String("expense_id", expenseID),
	)
	objID, err := primitive.ObjectIDFromHex(expenseID)
	if err != nil {
		db.log.Error("Invalid expense ID format",
			slog.String("expense_id", expenseID),
			slog.String("error", err.Error()),
		)
		return err
	}
	result, err := db.Expenses().DeleteOne(ctx, bson.M{
		"_id":     objID,
		"user_id": userID,
	})
	if err != nil {
		db.log.Error("Failed to delete expense",
			slog.Int64("user_id", userID),
			slog.String("expense_id", expenseID),
			slog.String("error", err.Error()),
		)
		return err
	}
	if result.DeletedCount == 0 {
		db.log.Warn("No expense deleted (not found or user mismatch)",
			slog.Int64("user_id", userID),
			slog.String("expense_id", expenseID),
		)
	} else {
		db.log.Info("Expense deleted successfully",
			slog.Int64("user_id", userID),
			slog.String("expense_id", expenseID),
		)
	}
	return nil
}

// GetSpendingSummary retrieves spending summary for a user within a date range
func (db *DB) GetSpendingSummary(ctx context.Context, userID int64, start, end time.Time) (*models.SpendingSummary, error) {
	db.log.Debug("Getting spending summary",
		slog.Int64("user_id", userID),
		slog.Time("start", start),
		slog.Time("end", end),
	)
	expenses, err := db.GetExpensesByUserIDAndDateRange(ctx, userID, start, end)
	if err != nil {
		return nil, err
	}

	summary := &models.SpendingSummary{
		ByCategory:      make(map[string]float64),
		CountByCategory: make(map[string]int),
		StartDate:       start,
		EndDate:         end,
	}

	for _, expense := range expenses {
		summary.Total += expense.Amount
		summary.ByCategory[expense.Category] += expense.Amount
		summary.CountByCategory[expense.Category]++
		summary.ExpenseCount++
	}

	db.log.Debug("Spending summary calculated",
		slog.Int64("user_id", userID),
		slog.Float64("total", summary.Total),
		slog.Int("count", summary.ExpenseCount),
		slog.Int("categories", len(summary.ByCategory)),
	)

	return summary, nil
}

// CategoryCache Operations

// GetCachedCategory retrieves cached category for a product
func (db *DB) GetCachedCategory(ctx context.Context, productName string) (*models.CategoryCache, error) {
	db.log.Debug("Getting cached category", slog.String("product", productName))
	var cache models.CategoryCache
	err := db.CategoryCache().FindOne(ctx, bson.M{"product_name": productName}).Decode(&cache)
	if err == mongo.ErrNoDocuments {
		db.log.Debug("No cached category found", slog.String("product", productName))
		return nil, nil
	}
	if err != nil {
		db.log.Error("Failed to get cached category",
			slog.String("product", productName),
			slog.String("error", err.Error()),
		)
		return nil, err
	}
	db.log.Debug("Cached category found",
		slog.String("product", productName),
		slog.String("category", cache.Category),
	)
	return &cache, err
}

// CacheCategory stores a category in cache
func (db *DB) CacheCategory(ctx context.Context, cache *models.CategoryCache) error {
	cache.CreatedAt = time.Now()
	cache.UpdatedAt = time.Now()
	db.log.Debug("Caching category",
		slog.String("product", cache.ProductName),
		slog.String("category", cache.Category),
	)
	_, err := db.CategoryCache().UpdateOne(ctx,
		bson.M{"product_name": cache.ProductName},
		bson.M{"$set": cache},
		options.Update().SetUpsert(true),
	)
	if err != nil {
		db.log.Error("Failed to cache category",
			slog.String("product", cache.ProductName),
			slog.String("error", err.Error()),
		)
	}
	return err
}

// AIInteraction Operations

// LogAIInteraction logs an AI interaction
func (db *DB) LogAIInteraction(ctx context.Context, interaction *models.AIInteraction) error {
	interaction.CreatedAt = time.Now()
	db.log.Debug("Logging AI interaction",
		slog.Int64("user_id", interaction.UserID),
		slog.String("product", interaction.ProductName),
		slog.String("category", interaction.Category),
		slog.Bool("success", interaction.Success),
		slog.Int64("response_time_ms", interaction.ResponseTimeMs),
	)
	_, err := db.AIInteractions().InsertOne(ctx, interaction)
	if err != nil {
		db.log.Error("Failed to log AI interaction", slog.String("error", err.Error()))
	}
	return err
}

// AIUsageStats Operations

// UpdateAIUsageStats atomically updates usage stats for a user/period
func (db *DB) UpdateAIUsageStats(ctx context.Context, userID int64, periodType string, periodStart, periodEnd time.Time, responseTimeMs int64, success bool, category string) error {
	db.log.Debug("Updating AI usage stats",
		slog.Int64("user_id", userID),
		slog.String("period_type", periodType),
		slog.String("category", category),
		slog.Bool("success", success),
	)

	filter := bson.M{
		"user_id":      userID,
		"period_type":  periodType,
		"period_start": periodStart,
	}

	// Build increment operations
	incFields := bson.M{
		"total_interactions":       1,
		"category_breakdown." + category: 1,
	}
	if success {
		incFields["successful_interactions"] = 1
	} else {
		incFields["failed_interactions"] = 1
	}

	// Try update first (works if document exists with correct structure)
	update := bson.M{
		"$inc": incFields,
		"$set": bson.M{
			"period_end": periodEnd,
			"updated_at": time.Now(),
		},
	}

	opts := options.Update()
	res, err := db.AIUsageStats().UpdateOne(ctx, filter, update, opts)
	if err != nil {
		// If update fails (e.g., conflict with old structure), delete and recreate
		if strings.Contains(err.Error(), "conflict") {
			db.log.Warn("AI usage stats conflict, recreating document",
				slog.Int64("user_id", userID),
				slog.String("period_type", periodType),
			)
			db.AIUsageStats().DeleteOne(ctx, filter)
			// Continue to create new document below
		} else {
			db.log.Error("Failed to update AI usage stats",
				slog.Int64("user_id", userID),
				slog.String("error", err.Error()),
			)
			return err
		}
	}

	// If no document was modified, create it with upsert
	if res == nil || res.MatchedCount == 0 {
		// Use upsert to create the document
		upsertUpdate := bson.M{
			"$inc": bson.M{
				"total_interactions":       1,
				"category_breakdown." + category: 1,
			},
			"$set": bson.M{
				"period_end":           periodEnd,
				"updated_at":           time.Now(),
				"user_id":              userID,
				"period_type":          periodType,
				"period_start":         periodStart,
				"created_at":           time.Now(),
				"avg_response_time_ms": 0,
			},
		}

		upsertOpts := options.Update().SetUpsert(true)
		_, err := db.AIUsageStats().UpdateOne(ctx, filter, upsertUpdate, upsertOpts)
		if err != nil {
			db.log.Error("Failed to create AI usage stats",
				slog.Int64("user_id", userID),
				slog.String("error", err.Error()),
			)
		}
		return err
	}

	return nil
}

// GetAIUsageStats retrieves usage stats for a user/period
func (db *DB) GetAIUsageStats(ctx context.Context, userID int64, periodType string, periodStart time.Time) (*models.AIUsageStats, error) {
	db.log.Debug("Getting AI usage stats",
		slog.Int64("user_id", userID),
		slog.String("period_type", periodType),
	)
	var stats models.AIUsageStats
	filter := bson.M{
		"user_id":      userID,
		"period_type":  periodType,
		"period_start": periodStart,
	}
	err := db.AIUsageStats().FindOne(ctx, filter).Decode(&stats)
	if err == mongo.ErrNoDocuments {
		db.log.Debug("No AI usage stats found",
			slog.Int64("user_id", userID),
			slog.String("period_type", periodType),
		)
		return nil, nil
	}
	if err != nil {
		db.log.Error("Failed to get AI usage stats",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		return nil, err
	}
	db.log.Debug("AI usage stats retrieved",
		slog.Int64("user_id", userID),
		slog.Int("total_interactions", stats.TotalInteractions),
	)
	return &stats, err
}

// Settings Operations

// GetSettings retrieves user settings
func (db *DB) GetSettings(ctx context.Context, userID int64) (*models.Settings, error) {
	db.log.Debug("Getting user settings", slog.Int64("user_id", userID))
	var settings models.Settings
	err := db.Settings().FindOne(ctx, bson.M{"user_id": userID}).Decode(&settings)
	if err == mongo.ErrNoDocuments {
		db.log.Debug("No settings found, returning defaults", slog.Int64("user_id", userID))
		return &models.Settings{
			UserID:          userID,
			DefaultCurrency: "USD",
			Timezone:        "UTC",
		}, nil
	}
	if err != nil {
		db.log.Error("Failed to get settings",
			slog.Int64("user_id", userID),
			slog.String("error", err.Error()),
		)
		return nil, err
	}
	db.log.Debug("Settings retrieved",
		slog.Int64("user_id", userID),
		slog.String("timezone", settings.Timezone),
		slog.String("currency", settings.DefaultCurrency),
	)
	return &settings, err
}

// UpdateSettings updates user settings
func (db *DB) UpdateSettings(ctx context.Context, settings *models.Settings) error {
	settings.UpdatedAt = time.Now()
	if settings.CreatedAt.IsZero() {
		settings.CreatedAt = time.Now()
	}
	db.log.Info("Updating user settings",
		slog.Int64("user_id", settings.UserID),
		slog.String("timezone", settings.Timezone),
	)
	_, err := db.Settings().UpdateOne(ctx,
		bson.M{"user_id": settings.UserID},
		bson.M{"$set": settings},
		options.Update().SetUpsert(true),
	)
	if err != nil {
		db.log.Error("Failed to update settings",
			slog.Int64("user_id", settings.UserID),
			slog.String("error", err.Error()),
		)
	}
	return err
}

// GetSpendingAnalysis retrieves comprehensive spending statistics for AI analysis
func (db *DB) GetSpendingAnalysis(ctx context.Context, userID int64) (*models.SpendingAnalysis, error) {
	db.log.Info("Getting spending analysis", slog.Int64("user_id", userID))
	analysis := &models.SpendingAnalysis{}
	coll := db.Expenses()

	// 1. Total stats + date range
	cursor, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"user_id": userID}}},
		{{Key: "$group", Value: bson.M{
			"_id":        nil,
			"total":      bson.M{"$sum": "$amount"},
			"count":      bson.M{"$sum": 1},
			"avg":        bson.M{"$avg": "$amount"},
			"firstDate":  bson.M{"$min": "$created_at"},
			"lastDate":   bson.M{"$max": "$created_at"},
		}}},
	})
	if err != nil {
		db.log.Error("Failed to aggregate total stats", slog.String("error", err.Error()))
		return nil, err
	}
	defer cursor.Close(ctx)
	if cursor.Next(ctx) {
		var result struct {
			Total     float64   `bson:"total"`
			Count     int       `bson:"count"`
			Avg       float64   `bson:"avg"`
			FirstDate time.Time `bson:"firstDate"`
			LastDate  time.Time `bson:"lastDate"`
		}
		if err := cursor.Decode(&result); err == nil {
			analysis.TotalSpent = result.Total
			analysis.TotalTransactions = result.Count
			analysis.AvgTransaction = result.Avg
			analysis.DateRange.FirstExpense = result.FirstDate.Format("2006-01-02")
			analysis.DateRange.LastExpense = result.LastDate.Format("2006-01-02")
		}
	}

	// 2. By category
	cursor2, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"user_id": userID}}},
		{{Key: "$group", Value: bson.M{
			"_id":    "$category",
			"amount": bson.M{"$sum": "$amount"},
			"count":  bson.M{"$sum": 1},
		}}},
		{{Key: "$sort", Value: bson.M{"amount": -1}}},
	})
	if err != nil {
		return nil, err
	}
	defer cursor2.Close(ctx)
	for cursor2.Next(ctx) {
		var result struct {
			ID     string  `bson:"_id"`
			Amount float64 `bson:"amount"`
			Count  int     `bson:"count"`
		}
		if err := cursor2.Decode(&result); err == nil {
			analysis.Categories = append(analysis.Categories, models.CategoryStat{
				Name:   result.ID,
				Amount: result.Amount,
				Count:  result.Count,
			})
		}
	}

	// 3. Top merchants by amount
	cursor3, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"user_id": userID}}},
		{{Key: "$group", Value: bson.M{
			"_id":    "$product_name",
			"amount": bson.M{"$sum": "$amount"},
			"count":  bson.M{"$sum": 1},
		}}},
		{{Key: "$sort", Value: bson.M{"amount": -1}}},
		{{Key: "$limit", Value: 10}},
	})
	if err != nil {
		return nil, err
	}
	defer cursor3.Close(ctx)
	for cursor3.Next(ctx) {
		var result struct {
			ID     string  `bson:"_id"`
			Amount float64 `bson:"amount"`
			Count  int     `bson:"count"`
		}
		if err := cursor3.Decode(&result); err == nil {
			analysis.TopMerchants = append(analysis.TopMerchants, models.MerchantStat{
				Name:   result.ID,
				Amount: result.Amount,
				Count:  result.Count,
			})
		}
	}

	// 4. Repeat purchases (bought 2+ times)
	cursor4, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"user_id": userID}}},
		{{Key: "$group", Value: bson.M{
			"_id":    "$product_name",
			"amount": bson.M{"$sum": "$amount"},
			"count":  bson.M{"$sum": 1},
		}}},
		{{Key: "$match", Value: bson.M{"count": bson.M{"$gte": 2}}}},
		{{Key: "$sort", Value: bson.M{"count": -1}}},
		{{Key: "$limit", Value: 10}},
	})
	if err != nil {
		return nil, err
	}
	defer cursor4.Close(ctx)
	for cursor4.Next(ctx) {
		var result struct {
			ID     string  `bson:"_id"`
			Amount float64 `bson:"amount"`
			Count  int     `bson:"count"`
		}
		if err := cursor4.Decode(&result); err == nil {
			analysis.RepeatPurchases = append(analysis.RepeatPurchases, models.MerchantStat{
				Name:   result.ID,
				Amount: result.Amount,
				Count:  result.Count,
			})
		}
	}

	// 5. Monthly trends
	cursor5, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"user_id": userID}}},
		{{Key: "$group", Value: bson.M{
			"_id": bson.M{
				"year":  bson.M{"$year": "$created_at"},
				"month": bson.M{"$month": "$created_at"},
			},
			"amount": bson.M{"$sum": "$amount"},
			"count":  bson.M{"$sum": 1},
		}}},
		{{Key: "$sort", Value: bson.M{"_id.year": 1, "_id.month": 1}}},
	})
	if err != nil {
		return nil, err
	}
	defer cursor5.Close(ctx)
	for cursor5.Next(ctx) {
		var result struct {
			ID struct {
				Year  int `bson:"year"`
				Month int `bson:"month"`
			} `bson:"_id"`
			Amount float64 `bson:"amount"`
			Count  int     `bson:"count"`
		}
		if err := cursor5.Decode(&result); err == nil {
			monthStr := fmt.Sprintf("%04d-%02d", result.ID.Year, result.ID.Month)
			analysis.MonthlyTrends = append(analysis.MonthlyTrends, models.MonthStat{
				Month:  monthStr,
				Amount: result.Amount,
				Count:  result.Count,
			})
		}
	}

	// 6. Day of week
	cursor6, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"user_id": userID}}},
		{{Key: "$group", Value: bson.M{
			"_id":    bson.M{"$dayOfWeek": "$created_at"},
			"amount": bson.M{"$sum": "$amount"},
			"count":  bson.M{"$sum": 1},
		}}},
		{{Key: "$sort", Value: bson.M{"_id": 1}}},
	})
	if err != nil {
		return nil, err
	}
	defer cursor6.Close(ctx)
	dowMap := map[int]string{1: "Sunday", 2: "Monday", 3: "Tuesday", 4: "Wednesday", 5: "Thursday", 6: "Friday", 7: "Saturday"}
	for cursor6.Next(ctx) {
		var result struct {
			ID     int     `bson:"_id"`
			Amount float64 `bson:"amount"`
			Count  int     `bson:"count"`
		}
		if err := cursor6.Decode(&result); err == nil {
			analysis.DayOfWeek = append(analysis.DayOfWeek, models.DayOfWeekStat{
				Day:    dowMap[result.ID],
				Amount: result.Amount,
				Count:  result.Count,
			})
		}
	}

	// 7. Micro spending (<10)
	cursor7, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"user_id": userID, "amount": bson.M{"$lt": 10}}}},
		{{Key: "$group", Value: bson.M{
			"_id":    nil,
			"amount": bson.M{"$sum": "$amount"},
			"count":  bson.M{"$sum": 1},
		}}},
	})
	if err != nil {
		return nil, err
	}
	defer cursor7.Close(ctx)
	if cursor7.Next(ctx) {
		var result struct {
			Amount float64 `bson:"amount"`
			Count  int     `bson:"count"`
		}
		if err := cursor7.Decode(&result); err == nil {
			analysis.MicroSpending.Amount = result.Amount
			analysis.MicroSpending.Count = result.Count
		}
	}

	// 8. Large purchases (>100)
	cursor8, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"user_id": userID, "amount": bson.M{"$gt": 100}}}},
		{{Key: "$group", Value: bson.M{
			"_id":    nil,
			"amount": bson.M{"$sum": "$amount"},
			"count":  bson.M{"$sum": 1},
		}}},
	})
	if err != nil {
		return nil, err
	}
	defer cursor8.Close(ctx)
	if cursor8.Next(ctx) {
		var result struct {
			Amount float64 `bson:"amount"`
			Count  int     `bson:"count"`
		}
		if err := cursor8.Decode(&result); err == nil {
			analysis.LargePurchases.Amount = result.Amount
			analysis.LargePurchases.Count = result.Count
		}
	}

	db.log.Info("Spending analysis completed",
		slog.Int64("user_id", userID),
		slog.Int("total_transactions", analysis.TotalTransactions),
		slog.Float64("total_spent", analysis.TotalSpent),
		slog.Int("categories", len(analysis.Categories)),
		slog.Int("monthly_trends", len(analysis.MonthlyTrends)),
	)

	return analysis, nil
}
