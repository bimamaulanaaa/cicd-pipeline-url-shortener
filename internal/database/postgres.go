package database

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "github.com/lib/pq"
)

const pingTimeout = 5 * time.Second

func NewPostgresDB(dsn string) (*sql.DB, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open database connection: %w", err)
	}

	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), pingTimeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	return db, nil
}

func RunMigrations(db *sql.DB) error {
	migrations := []string{
		`CREATE TABLE IF NOT EXISTS urls (
			id          SERIAL PRIMARY KEY,
			short_code  VARCHAR(10)  UNIQUE NOT NULL,
			original_url TEXT        NOT NULL,
			created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
			click_count BIGINT       NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_urls_short_code    ON urls(short_code)`,
		`CREATE INDEX IF NOT EXISTS idx_urls_original_url  ON urls(original_url)`,
		`CREATE TABLE IF NOT EXISTS url_analytics (
			id          SERIAL PRIMARY KEY,
			short_code  VARCHAR(10)  NOT NULL REFERENCES urls(short_code) ON DELETE CASCADE,
			ip_address  VARCHAR(45),
			user_agent  TEXT,
			clicked_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_analytics_short_code ON url_analytics(short_code)`,
		`CREATE INDEX IF NOT EXISTS idx_analytics_clicked_at ON url_analytics(clicked_at)`,
		`ALTER TABLE urls ADD COLUMN IF NOT EXISTS qr_s3_key VARCHAR(255)`,
	}

	for _, query := range migrations {
		if _, err := db.Exec(query); err != nil {
			return fmt.Errorf("migration failed: %w\nquery: %s", err, query)
		}
	}

	return nil
}
