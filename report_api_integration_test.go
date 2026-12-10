package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestReportSubmissionPersistsOutboxAndEnforcesIdempotency(t *testing.T) {
	db := openIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		t.Fatal(err)
	}
	key := "api-flow-" + hex.EncodeToString(keyBytes)
	app := &App{db: db, apiKey: integrationAPIKey}
	input := recentSampleInput()
	t.Cleanup(func() {
		_, err := db.Exec(ctx, "DELETE FROM reports WHERE idempotency_key = $1", key)
		if err != nil {
			t.Errorf("cleanup report: %v", err)
		}
	})

	first := postTestReport(t, app, key, input)
	if first.Code != http.StatusAccepted {
		t.Fatalf("submit returned %d: %s", first.Code, first.Body.String())
	}
	id := reportIDFromResponse(t, first)

	var reportCount, outboxCount int
	if err := db.QueryRow(ctx,
		"SELECT count(*) FROM reports WHERE idempotency_key = $1", key,
	).Scan(&reportCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx,
		"SELECT count(*) FROM report_outbox WHERE report_id = $1", id,
	).Scan(&outboxCount); err != nil {
		t.Fatal(err)
	}
	if reportCount != 1 || outboxCount != 1 {
		t.Fatalf("expected one report and one outbox event; got %d and %d",
			reportCount, outboxCount)
	}

	repeated := postTestReport(t, app, key, input)
	if repeated.Code != http.StatusAccepted || reportIDFromResponse(t, repeated) != id {
		t.Fatalf("idempotent submission returned %d: %s",
			repeated.Code, repeated.Body.String())
	}

	changed := input
	changed.Shares++
	conflict := postTestReport(t, app, key, changed)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("changed duplicate returned %d, want 409", conflict.Code)
	}

	request := httptest.NewRequest(http.MethodPost, "/v1/reports", nil)
	request.Header.Set("Idempotency-Key", key)
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated submission returned %d, want 401", response.Code)
	}
}
