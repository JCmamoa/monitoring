package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

const worldBankGDPGrowthIndicator = "NY.GDP.MKTP.KD.ZG"

var worldBankCountryRE = regexp.MustCompile(`^[A-Z]{2}$`)

type WorldBankClient struct {
	baseURL    string
	httpClient *http.Client
}

type WorldBankObservation struct {
	CountryCode string    `json:"country_code"`
	CountryISO3 string    `json:"country_iso3"`
	Indicator   string    `json:"indicator"`
	Year        int       `json:"year"`
	Value       string    `json:"value"`
	Unit        string    `json:"unit"`
	SourceURL   string    `json:"source_url"`
	RetrievedAt time.Time `json:"retrieved_at"`
}

type worldBankRecord struct {
	CountryISO3 string   `json:"countryiso3code"`
	Date        string   `json:"date"`
	Value       *float64 `json:"value"`
	Unit        string   `json:"unit"`
}

func NewWorldBankClient() *WorldBankClient {
	return &WorldBankClient{
		baseURL: "https://api.worldbank.org/v2",
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
		},
	}
}

func (c *WorldBankClient) LatestGDPGrowth(
	ctx context.Context,
	countryCode string,
) (WorldBankObservation, error) {
	if !worldBankCountryRE.MatchString(countryCode) {
		return WorldBankObservation{}, errors.New("country_code must be a two-letter uppercase ISO code")
	}

	endpoint, err := url.Parse(c.baseURL)
	if err != nil {
		return WorldBankObservation{}, fmt.Errorf("invalid World Bank API URL: %w", err)
	}
	endpoint.Path = endpoint.Path + "/country/" + countryCode +
		"/indicator/" + worldBankGDPGrowthIndicator
	query := endpoint.Query()
	query.Set("format", "json")
	query.Set("per_page", "10")
	endpoint.RawQuery = query.Encode()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return WorldBankObservation{}, fmt.Errorf("create World Bank request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return WorldBankObservation{}, fmt.Errorf("request World Bank data: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return WorldBankObservation{}, fmt.Errorf("World Bank returned HTTP %d", response.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return WorldBankObservation{}, fmt.Errorf("read World Bank response: %w", err)
	}
	var envelope []json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil || len(envelope) < 2 {
		return WorldBankObservation{}, errors.New("invalid World Bank response format")
	}
	var records []worldBankRecord
	if err := json.Unmarshal(envelope[1], &records); err != nil {
		return WorldBankObservation{}, fmt.Errorf("decode World Bank observations: %w", err)
	}
	for _, record := range records {
		if record.Value == nil {
			continue
		}
		year, err := strconv.Atoi(record.Date)
		if err != nil || year < 1900 || year > time.Now().UTC().Year() {
			continue
		}
		return WorldBankObservation{
			CountryCode: countryCode,
			CountryISO3: record.CountryISO3,
			Indicator:   worldBankGDPGrowthIndicator,
			Year:        year,
			Value:       strconv.FormatFloat(*record.Value, 'f', -1, 64),
			Unit:        record.Unit,
			SourceURL:   endpoint.String(),
			RetrievedAt: time.Now().UTC(),
		}, nil
	}
	return WorldBankObservation{}, errors.New("World Bank returned no non-null GDP growth observations")
}
