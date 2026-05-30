package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/joho/godotenv"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func main() {
	// Load .env file
	if err := godotenv.Load("../.env"); err != nil {
		log.Println("Warning: .env file not found, using environment variables")
	}

	mongoURI := os.Getenv("MONGO_URI")
	if mongoURI == "" {
		mongoURI = "mongodb://localhost:27017"
	}

	dbName := os.Getenv("MONGO_DATABASE")
	if dbName == "" {
		dbName = "finance_bot"
	}

	fmt.Printf("Connecting to MongoDB...\n")
	fmt.Printf("Database: %s\n\n", dbName)

	// Connect to MongoDB
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := mongo.Connect(ctx, options.Client().ApplyURI(mongoURI))
	if err != nil {
		log.Fatalf("Failed to connect to MongoDB: %v", err)
	}
	defer client.Disconnect(ctx)

	// Ping the database
	if err := client.Ping(ctx, nil); err != nil {
		log.Fatalf("Failed to ping MongoDB: %v", err)
	}

	fmt.Println("✅ Connected to MongoDB")

	db := client.Database(dbName)

	// Run migrations
	if err := runMigrations(db); err != nil {
		log.Fatalf("Migration failed: %v", err)
	}

	fmt.Println("\n✅ All migrations completed successfully!")
}

func runMigrations(db *mongo.Database) error {
	// Create users collection
	if err := createUsersCollection(db); err != nil {
		return fmt.Errorf("failed to create users collection: %w", err)
	}

	// Create expenses collection
	if err := createExpensesCollection(db); err != nil {
		return fmt.Errorf("failed to create expenses collection: %w", err)
	}

	// Create category_cache collection
	if err := createCategoryCacheCollection(db); err != nil {
		return fmt.Errorf("failed to create category_cache collection: %w", err)
	}

	// Create settings collection
	if err := createSettingsCollection(db); err != nil {
		return fmt.Errorf("failed to create settings collection: %w", err)
	}

	// Create ai_interactions collection
	if err := createAIInteractionsCollection(db); err != nil {
		return fmt.Errorf("failed to create ai_interactions collection: %w", err)
	}

	// Create ai_usage_stats collection
	if err := createAIUsageStatsCollection(db); err != nil {
		return fmt.Errorf("failed to create ai_usage_stats collection: %w", err)
	}

	return nil
}

func createUsersCollection(db *mongo.Database) error {
	ctx := context.Background()
	collectionName := "users"

	// Try to create collection (will fail if exists, that's ok)
	err := db.CreateCollection(ctx, collectionName)
	if err != nil && !isCollectionExists(err) {
		return err
	}

	// Create indexes
	collection := db.Collection(collectionName)
	indexes := []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "user_id", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys:    bson.D{{Key: "chat_id", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
	}

	_, err = collection.Indexes().CreateMany(ctx, indexes)
	if err != nil {
		return fmt.Errorf("failed to create indexes: %w", err)
	}

	fmt.Printf("✅ Created collection: %s\n", collectionName)
	return nil
}

func createExpensesCollection(db *mongo.Database) error {
	ctx := context.Background()
	collectionName := "expenses"

	err := db.CreateCollection(ctx, collectionName)
	if err != nil && !isCollectionExists(err) {
		return err
	}

	collection := db.Collection(collectionName)
	indexes := []mongo.IndexModel{
		{
			Keys: bson.D{{Key: "user_id", Value: 1}},
		},
		{
			Keys: bson.D{{Key: "created_at", Value: -1}},
		},
		{
			Keys: bson.D{
				{Key: "user_id", Value: 1},
				{Key: "created_at", Value: -1},
			},
		},
	}

	_, err = collection.Indexes().CreateMany(ctx, indexes)
	if err != nil {
		return fmt.Errorf("failed to create indexes: %w", err)
	}

	fmt.Printf("✅ Created collection: %s\n", collectionName)
	return nil
}

func createCategoryCacheCollection(db *mongo.Database) error {
	ctx := context.Background()
	collectionName := "category_cache"

	err := db.CreateCollection(ctx, collectionName)
	if err != nil && !isCollectionExists(err) {
		return err
	}

	collection := db.Collection(collectionName)
	index := mongo.IndexModel{
		Keys:    bson.D{{Key: "product_name", Value: 1}},
		Options: options.Index().SetUnique(true),
	}

	_, err = collection.Indexes().CreateOne(ctx, index)
	if err != nil {
		return fmt.Errorf("failed to create index: %w", err)
	}

	fmt.Printf("✅ Created collection: %s\n", collectionName)
	return nil
}

func createSettingsCollection(db *mongo.Database) error {
	ctx := context.Background()
	collectionName := "settings"

	err := db.CreateCollection(ctx, collectionName)
	if err != nil && !isCollectionExists(err) {
		return err
	}

	collection := db.Collection(collectionName)
	index := mongo.IndexModel{
		Keys:    bson.D{{Key: "user_id", Value: 1}},
		Options: options.Index().SetUnique(true),
	}

	_, err = collection.Indexes().CreateOne(ctx, index)
	if err != nil {
		return fmt.Errorf("failed to create index: %w", err)
	}

	fmt.Printf("✅ Created collection: %s\n", collectionName)
	return nil
}

func createAIInteractionsCollection(db *mongo.Database) error {
	ctx := context.Background()
	collectionName := "ai_interactions"

	err := db.CreateCollection(ctx, collectionName)
	if err != nil && !isCollectionExists(err) {
		return err
	}

	collection := db.Collection(collectionName)
	indexes := []mongo.IndexModel{
		{
			Keys: bson.D{{Key: "user_id", Value: 1}},
		},
		{
			Keys: bson.D{{Key: "created_at", Value: -1}},
		},
		{
			Keys: bson.D{
				{Key: "user_id", Value: 1},
				{Key: "created_at", Value: -1},
			},
		},
	}

	_, err = collection.Indexes().CreateMany(ctx, indexes)
	if err != nil {
		return fmt.Errorf("failed to create indexes: %w", err)
	}

	fmt.Printf("✅ Created collection: %s\n", collectionName)
	return nil
}

func createAIUsageStatsCollection(db *mongo.Database) error {
	ctx := context.Background()
	collectionName := "ai_usage_stats"

	err := db.CreateCollection(ctx, collectionName)
	if err != nil && !isCollectionExists(err) {
		return err
	}

	collection := db.Collection(collectionName)
	index := mongo.IndexModel{
		Keys: bson.D{
			{Key: "user_id", Value: 1},
			{Key: "period_type", Value: 1},
			{Key: "period_start", Value: 1},
		},
		Options: options.Index().SetUnique(true),
	}

	_, err = collection.Indexes().CreateOne(ctx, index)
	if err != nil {
		return fmt.Errorf("failed to create index: %w", err)
	}

	fmt.Printf("✅ Created collection: %s\n", collectionName)
	return nil
}

func isCollectionExists(err error) bool {
	if err == nil {
		return false
	}
	// Check if error contains "already exists"
	errStr := err.Error()
	return contains(errStr, "already exists") || contains(errStr, "NamespaceExists")
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsHelper(s, substr))
}

func containsHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}