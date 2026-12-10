package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestIntegrationReportLifecycle(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not configured")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var databaseName string
	if err := db.QueryRow(ctx, "SELECT current_database()").
		Scan(&databaseName); err != nil {
		t.Fatal(err)
	}

	if databaseName != "platform_test" {
		t.Fatal("integration tests must use the platform_test database")
	}

	var queued int
	if err := db.QueryRow(ctx, `
		SELECT count(*) FROM reports WHERE status = 'queued'`,
	).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued != 0 {
		t.Fatal("test database has pending reports; investigate before testing")
	}

	app := &App{
		db:     db,
		apiKey: strings.Repeat("b", 32),
	}
	handler := app.Handler()

	randomBytes := make([]byte, 16)
	if _, err := rand.Read(randomBytes); err != nil {
		t.Fatal(err)
	}
	key := "integration-" + hex.EncodeToString(randomBytes)

	// Delete only the report created by this test.
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(), 5*time.Second,
		)
		defer cleanupCancel()

		if _, err := db.Exec(cleanupCtx,
			"DELETE FROM reports WHERE idempotency_key = $1", key,
		); err != nil {
			t.Errorf("test cleanup failed: %v", err)
		}
	}()

	input := sampleInput()
	input.AsOf = time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")

	post := func(in Input) *httptest.ResponseRecorder {
		t.Helper()

		payload, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}

		req := httptest.NewRequest(
			http.MethodPost,
			"/v1/reports",
			strings.NewReader(string(payload)),
		)
		req = req.WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+app.apiKey)
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("Content-Type", "application/json")

		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}

	first := post(input)
	if first.Code != http.StatusAccepted {
		t.Fatalf("submission failed: status=%d body=%s",
			first.Code, first.Body.String())
	}

	var submitted struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &submitted); err != nil {
		t.Fatal(err)
	}
	if submitted.ID == "" || submitted.Status != "queued" {
		t.Fatalf("unexpected submission: %+v", submitted)
	}

	repeated := post(input)
	if repeated.Code != http.StatusAccepted {
		t.Fatalf("repeated submission failed: %s", repeated.Body.String())
	}

	var duplicate struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(repeated.Body.Bytes(), &duplicate); err != nil {
		t.Fatal(err)
	}
	if duplicate.ID != submitted.ID {
		t.Fatal("idempotency failed: repeated request returned another ID")
	}

	var count int
	if err := db.QueryRow(ctx, `
		SELECT count(*) FROM reports WHERE idempotency_key = $1`,
		key).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("got %d reports, want exactly 1", count)
	}

	changed := input
	changed.Shares++
	conflict := post(changed)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("got status %d, want 409", conflict.Code)
	}

	found, err := app.ProcessReport(ctx, submitted.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("worker did not find the queued report")
	}

	req := httptest.NewRequest(
		http.MethodGet,
		"/v1/reports/"+submitted.ID,
		nil,
	)
	req = req.WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+app.apiKey)

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)

	if response.Code != http.StatusOK {
		t.Fatalf("retrieval failed: status=%d body=%s",
			response.Code, response.Body.String())
	}

	var report struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Result Result `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}

	if report.ID != submitted.ID || report.Status != "done" {
		t.Fatalf("unexpected report: id=%s status=%s", report.ID, report.Status)
	}
	if len(report.Result.Years) != input.Years {
		t.Fatalf("got %d projected years, want %d",
			len(report.Result.Years), input.Years)
	}
	if report.Result.Years[0].PortfolioDividend != "21000" {
		t.Fatalf("unexpected dividend: %s",
			report.Result.Years[0].PortfolioDividend)
	}

	found, err = app.ProcessReport(ctx, submitted.ID)
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatal("completed report should not be processed again")
	}
}
