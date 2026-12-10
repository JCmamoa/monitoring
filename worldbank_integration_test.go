package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorldBankIndicatorIsPersistedAndServedFromCache(t *testing.T) {
	db := openIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`[
			{"page":1,"pages":1},
			[{"countryiso3code":"USA","date":"2024","value":2.75,"unit":"annual %"}]
		]`))
	}))
	defer provider.Close()

	app := &App{
		db:        db,
		apiKey:    integrationAPIKey,
		worldBank: &WorldBankClient{baseURL: provider.URL + "/v2", httpClient: provider.Client()},
	}
	country := "US"
	_, _ = db.Exec(ctx, `
		DELETE FROM world_bank_observations
		WHERE country_code = $1 AND indicator = $2
	`, country, worldBankGDPGrowthIndicator)
	t.Cleanup(func() {
		_, err := db.Exec(ctx, `
			DELETE FROM world_bank_observations
			WHERE country_code = $1 AND indicator = $2
		`, country, worldBankGDPGrowthIndicator)
		if err != nil {
			t.Errorf("cleanup World Bank observation: %v", err)
		}
	})

	request := func(token string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(
			http.MethodGet, "/v1/indicators/world-bank/"+country, nil,
		)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, req)
		return response
	}

	first := request(app.apiKey)
	if first.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("initial fetch returned %d after %d provider calls: %s",
			first.Code, calls.Load(), first.Body.String())
	}
	var stored int
	if err := db.QueryRow(ctx, `
		SELECT count(*) FROM world_bank_observations
		WHERE country_code = $1 AND indicator = $2 AND value = 2.75
	`, country, worldBankGDPGrowthIndicator).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 1 {
		t.Fatalf("expected persisted observation, got %d", stored)
	}

	cached := request(app.apiKey)
	if cached.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("cached fetch returned %d after %d provider calls: %s",
			cached.Code, calls.Load(), cached.Body.String())
	}
	if unauthorized := request(""); unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated fetch returned %d, want 401", unauthorized.Code)
	}
}
