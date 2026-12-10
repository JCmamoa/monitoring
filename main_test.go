package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func sampleInput() Input {
	return Input{
		Country:             "USA",
		Currency:            "USD",
		Shares:              100,
		AnnualDividendMinor: 200,
		GrowthBPS:           500,
		Years:               2,
		AsOf:                "2025-01-01",
		Source:              "synthetic",
	}
}

func testNow() time.Time {
	return time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
}

func TestCalculate(t *testing.T) {
	result, err := Calculate(sampleInput(), testNow())
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Years) != 2 {
		t.Fatalf("got %d years, want 2", len(result.Years))
	}

	first := result.Years[0]
	if first.DividendPerShare != "210" {
		t.Fatalf("first-year dividend: got %s, want 210",
			first.DividendPerShare)
	}
	if first.PortfolioDividend != "21000" {
		t.Fatalf("first-year total: got %s, want 21000",
			first.PortfolioDividend)
	}

	second := result.Years[1]
	if second.DividendPerShare != "221" {
		t.Fatalf("half-up rounding: got %s, want 221",
			second.DividendPerShare)
	}
	if second.PortfolioDividend != "22100" {
		t.Fatalf("second-year total: got %s, want 22100",
			second.PortfolioDividend)
	}
}

func TestZeroGrowth(t *testing.T) {
	in := sampleInput()
	in.GrowthBPS = 0

	result, err := Calculate(in, testNow())
	if err != nil {
		t.Fatal(err)
	}

	for _, year := range result.Years {
		if year.DividendPerShare != "200" {
			t.Fatalf("year %d: got %s, want 200",
				year.Year, year.DividendPerShare)
		}
	}
}

func TestFullDividendCut(t *testing.T) {
	in := sampleInput()
	in.GrowthBPS = -10000

	result, err := Calculate(in, testNow())
	if err != nil {
		t.Fatal(err)
	}

	for _, year := range result.Years {
		if year.PortfolioDividend != "0" {
			t.Fatalf("year %d: got %s, want 0",
				year.Year, year.PortfolioDividend)
		}
	}
}

func TestInvalidInputs(t *testing.T) {
	cases := []struct {
		name   string
		change func(*Input)
	}{
		{"invalid country", func(in *Input) { in.Country = "US" }},
		{"invalid currency", func(in *Input) { in.Currency = "usd" }},
		{"zero shares", func(in *Input) { in.Shares = 0 }},
		{"negative dividend", func(in *Input) {
			in.AnnualDividendMinor = -1
		}},
		{"growth below limit", func(in *Input) {
			in.GrowthBPS = -10001
		}},
		{"growth above limit", func(in *Input) {
			in.GrowthBPS = 10001
		}},
		{"zero years", func(in *Input) { in.Years = 0 }},
		{"too many years", func(in *Input) { in.Years = 31 }},
		{"future observation", func(in *Input) {
			in.AsOf = "2099-01-01"
		}},
		{"invalid date", func(in *Input) {
			in.AsOf = "not-a-date"
		}},
		{"unsupported source", func(in *Input) {
			in.Source = "unverified-provider"
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := sampleInput()
			tc.change(&in)

			if _, err := Calculate(in, testNow()); err == nil {
				t.Fatal("invalid input was accepted")
			}
		})
	}
}

func TestSyntheticWarning(t *testing.T) {
	result, err := Calculate(sampleInput(), testNow())
	if err != nil {
		t.Fatal(err)
	}

	for _, warning := range result.Warnings {
		if warning == "Synthetic demonstration input." {
			return
		}
	}
	t.Fatal("synthetic input warning is missing")
}

func TestHealthEndpoint(t *testing.T) {
	app := &App{apiKey: strings.Repeat("a", 32)}
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	response := httptest.NewRecorder()

	app.Handler().ServeHTTP(response, req)

	if response.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", response.Code)
	}
}

func TestAuthentication(t *testing.T) {
	app := &App{apiKey: strings.Repeat("a", 32)}

	for _, token := range []string{"", "Bearer incorrect-secret"} {
		req := httptest.NewRequest(
			http.MethodPost,
			"/v1/reports",
			strings.NewReader("{}"),
		)
		req.Header.Set("Authorization", token)
		response := httptest.NewRecorder()

		app.Handler().ServeHTTP(response, req)

		if response.Code != http.StatusUnauthorized {
			t.Fatalf("got %d, want 401", response.Code)
		}
	}
}

func TestInvalidRequests(t *testing.T) {
	app := &App{apiKey: strings.Repeat("a", 32)}

	cases := []struct {
		name string
		key  string
		body string
	}{
		{
			name: "missing idempotency key",
			key:  "",
			body: "{}",
		},
		{
			name: "unknown field",
			key:  "security-test-001",
			body: `{"unexpected":true}`,
		},
		{
			name: "multiple JSON objects",
			key:  "security-test-002",
			body: `{} {}`,
		},
		{
			name: "malformed JSON",
			key:  "security-test-003",
			body: `{"country":`,
		},
		{
			name: "invalid input",
			key:  "security-test-004",
			body: `{}`,
		},
		{
			name: "oversized request",
			key:  "security-test-005",
			body: `{"source":"` + strings.Repeat("x", 70<<10) + `"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(
				http.MethodPost,
				"/v1/reports",
				strings.NewReader(tc.body),
			)
			req.Header.Set("Authorization", "Bearer "+app.apiKey)
			req.Header.Set("Idempotency-Key", tc.key)

			response := httptest.NewRecorder()
			app.Handler().ServeHTTP(response, req)

			if response.Code != http.StatusBadRequest {
				t.Fatalf("got %d, want 400; body=%s",
					response.Code, response.Body.String())
			}
		})
	}
}
