package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const integrationAPIKey = "integration-test-key-which-is-long-enough"

func TestMain(m *testing.M) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		os.Exit(m.Run())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		cancel()
		fmt.Fprintf(os.Stderr, "open integration database: %v\n", err)
		os.Exit(1)
	}
	var name string
	if err := db.QueryRow(ctx, "SELECT current_database()").Scan(&name); err != nil {
		db.Close()
		cancel()
		fmt.Fprintf(os.Stderr, "identify integration database: %v\n", err)
		os.Exit(1)
	}
	if name != "platform_test" {
		db.Close()
		cancel()
		fmt.Fprintf(os.Stderr, "refusing to migrate non-test database %q\n", name)
		os.Exit(1)
	}
	for _, file := range []string{
		"migrations/001_init.sql",
		"migrations/002_rabbitmq_outbox.sql",
		"migrations/003_world_bank_cache.sql",
	} {
		migration, err := os.ReadFile(file)
		if err == nil {
			_, err = db.Exec(ctx, string(migration))
		}
		if err != nil {
			db.Close()
			cancel()
			fmt.Fprintf(os.Stderr, "apply %s: %v\n", file, err)
			os.Exit(1)
		}
	}
	db.Close()
	cancel()
	os.Exit(m.Run())
}

func openIntegrationDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)

	var name string
	if err := db.QueryRow(ctx, "SELECT current_database()").Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "platform_test" {
		t.Fatalf("integration tests require platform_test, got %q", name)
	}
	return db
}

func postTestReport(
	t *testing.T,
	app *App,
	key string,
	input Input,
) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(
		http.MethodPost, "/v1/reports", strings.NewReader(string(body)),
	)
	request.Header.Set("Authorization", "Bearer "+app.apiKey)
	request.Header.Set("Idempotency-Key", key)
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, request)
	return response
}

func recentSampleInput() Input {
	input := sampleInput()
	input.AsOf = time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	return input
}

func reportIDFromResponse(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.ID == "" {
		t.Fatal("response did not include a report ID")
	}
	return body.ID
}
