package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWorkerProcessesAndServesPersistedReport(t *testing.T) {
	db := openIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		t.Fatal(err)
	}
	key := "worker-flow-" + hex.EncodeToString(keyBytes)
	app := &App{db: db, apiKey: integrationAPIKey}
	t.Cleanup(func() {
		_, err := db.Exec(ctx, "DELETE FROM reports WHERE idempotency_key = $1", key)
		if err != nil {
			t.Errorf("cleanup report: %v", err)
		}
	})

	submitted := postTestReport(t, app, key, recentSampleInput())
	if submitted.Code != http.StatusAccepted {
		t.Fatalf("submit returned %d: %s", submitted.Code, submitted.Body.String())
	}
	id := reportIDFromResponse(t, submitted)

	processed, err := app.ProcessReport(ctx, id)
	if err != nil || !processed {
		t.Fatalf("worker result processed=%t err=%v", processed, err)
	}
	processedAgain, err := app.ProcessReport(ctx, id)
	if err != nil || processedAgain {
		t.Fatalf("duplicate delivery processed=%t err=%v", processedAgain, err)
	}

	request := httptest.NewRequest(http.MethodGet, "/v1/reports/"+id, nil)
	request.Header.Set("Authorization", "Bearer "+app.apiKey)
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("fetch returned %d: %s", response.Code, response.Body.String())
	}
	var result struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Result Result `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.ID != id || result.Status != "done" || len(result.Result.Years) == 0 {
		t.Fatalf("unexpected report result: %+v", result)
	}

	unauthorized := httptest.NewRequest(http.MethodGet, "/v1/reports/"+id, nil)
	unauthorizedResponse := httptest.NewRecorder()
	app.Handler().ServeHTTP(unauthorizedResponse, unauthorized)
	if unauthorizedResponse.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated fetch returned %d, want 401", unauthorizedResponse.Code)
	}
}
