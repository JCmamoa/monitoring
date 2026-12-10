package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorldBankLatestGDPGrowth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/country/US/indicator/"+worldBankGDPGrowthIndicator {
			t.Fatalf("unexpected World Bank path: %s", r.URL.Path)
		}
		if r.URL.Query().Get("format") != "json" {
			t.Fatalf("missing JSON format query: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`[
			{"page":1,"pages":1},
			[{"countryiso3code":"USA","date":"2024","value":2.5,"unit":"annual %"}]
		]`))
	}))
	defer server.Close()

	client := &WorldBankClient{
		baseURL:    server.URL + "/v2",
		httpClient: server.Client(),
	}
	observation, err := client.LatestGDPGrowth(context.Background(), "US")
	if err != nil {
		t.Fatal(err)
	}
	if observation.CountryISO3 != "USA" ||
		observation.Year != 2024 ||
		observation.Value != "2.5" ||
		observation.Indicator != worldBankGDPGrowthIndicator {
		t.Fatalf("unexpected observation: %+v", observation)
	}
}

func TestWorldBankRejectsInvalidCountryAndEmptySeries(t *testing.T) {
	client := &WorldBankClient{
		baseURL:    "https://example.invalid/v2",
		httpClient: http.DefaultClient,
	}
	if _, err := client.LatestGDPGrowth(context.Background(), "usa"); err == nil {
		t.Fatal("lowercase country code was accepted")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"page":1},[{"countryiso3code":"USA","date":"2024","value":null}]]`))
	}))
	defer server.Close()
	client.baseURL = server.URL + "/v2"
	client.httpClient = server.Client()
	if _, err := client.LatestGDPGrowth(context.Background(), "US"); err == nil ||
		!strings.Contains(err.Error(), "no non-null") {
		t.Fatalf("unexpected empty-series error: %v", err)
	}
}
