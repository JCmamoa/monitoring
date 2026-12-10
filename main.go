package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	codeRE = regexp.MustCompile(`^[A-Z]{3}$`)
	idRE   = regexp.MustCompile(`^[a-f0-9]{32}$`)
	keyRE  = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)

	requestDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name: "http_request_duration_seconds",
			Help: "Duration of report API requests.",
		},
		[]string{"route", "method", "status"},
	)

	processed = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "reports_processed_total",
			Help: "Committed report processing outcomes.",
		},
		[]string{"outcome"},
	)

	reportQueueDepth = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "report_queue_depth",
			Help: "Number of reports waiting to be processed.",
		},
	)

	reportQueueOldestAge = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "report_queue_oldest_age_seconds",
			Help: "Age of the oldest queued report in seconds.",
		},
	)

	outboxPublish = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "report_outbox_publish_total",
			Help: "Report outbox publication outcomes.",
		},
		[]string{"outcome"},
	)
)

type Input struct {
	Country             string `json:"country"`
	Currency            string `json:"currency"`
	Shares              int64  `json:"shares"`
	AnnualDividendMinor int64  `json:"annual_dividend_minor"`
	GrowthBPS           int64  `json:"growth_bps"`
	Years               int    `json:"years"`
	AsOf                string `json:"as_of"`
	Source              string `json:"source"`
}

type YearResult struct {
	Year              int    `json:"year"`
	DividendPerShare  string `json:"dividend_per_share_minor"`
	PortfolioDividend string `json:"portfolio_dividend_minor"`
}

type Result struct {
	ModelVersion string       `json:"model_version"`
	Input        Input        `json:"input"`
	CalculatedAt string       `json:"calculated_at"`
	Warnings     []string     `json:"warnings"`
	Years        []YearResult `json:"years"`
}

func (in Input) Validate(now time.Time) error {
	if !codeRE.MatchString(in.Country) || !codeRE.MatchString(in.Currency) {
		return errors.New("country and currency must have three uppercase letters")
	}
	if in.Shares < 1 || in.Shares > 1_000_000_000 {
		return errors.New("shares must be between 1 and 1000000000")
	}
	if in.AnnualDividendMinor < 0 || in.AnnualDividendMinor > 1_000_000_000 {
		return errors.New("annual_dividend_minor is outside the allowed range")
	}
	if in.GrowthBPS < -10000 || in.GrowthBPS > 10000 {
		return errors.New("growth_bps must be between -10000 and 10000")
	}
	if in.Years < 1 || in.Years > 30 {
		return errors.New("years must be between 1 and 30")
	}
	date, err := time.Parse("2006-01-02", in.AsOf)
	if err != nil || date.After(now.UTC()) {
		return errors.New("as_of must be a valid non-future date")
	}
	if in.Source != "synthetic" && in.Source != "user-supplied" {
		return errors.New("source must be synthetic or user-supplied")
	}
	return nil
}

func Calculate(in Input, now time.Time) (Result, error) {
	if err := in.Validate(now); err != nil {
		return Result{}, err
	}

	result := Result{
		ModelVersion: "constant-growth-v1",
		Input:        in,
		CalculatedAt: now.UTC().Format(time.RFC3339),
		Warnings: []string{
			"Scenario estimate; dividends are not guaranteed.",
			"Baseline is not independently verified.",
			"Excludes taxes, fees, FX conversion, and corporate actions.",
		},
		Years: make([]YearResult, 0, in.Years),
	}

	if in.Source == "synthetic" {
		result.Warnings = append(
			result.Warnings, "Synthetic demonstration input.",
		)
	}

	date, _ := time.Parse("2006-01-02", in.AsOf)
	if now.Sub(date) > 400*24*time.Hour {
		result.Warnings = append(
			result.Warnings, "Baseline is older than 400 days.",
		)
	}

	value := new(big.Rat).SetInt64(in.AnnualDividendMinor)
	factor := big.NewRat(10000+in.GrowthBPS, 10000)

	for year := 1; year <= in.Years; year++ {
		value.Mul(value, factor)

		rounded := new(big.Int)
		remainder := new(big.Int)
		rounded.QuoRem(value.Num(), value.Denom(), remainder)

		if new(big.Int).Lsh(remainder, 1).Cmp(value.Denom()) >= 0 {
			rounded.Add(rounded, big.NewInt(1))
		}

		total := new(big.Int).Mul(rounded, big.NewInt(in.Shares))
		result.Years = append(result.Years, YearResult{
			Year:              year,
			DividendPerShare:  rounded.String(),
			PortfolioDividend: total.String(),
		})
	}

	return result, nil
}

type App struct {
	db        *pgxpool.Pool
	apiKey    string
	broker    *Broker
	worldBank *WorldBankClient
}

type PermanentError struct {
	err error
}

func (e *PermanentError) Error() string {
	return e.err.Error()
}

func (e *PermanentError) Unwrap() error {
	return e.err
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

func measured(route string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next(sw, r)
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		requestDuration.WithLabelValues(
			route, r.Method, fmt.Sprint(status),
		).Observe(time.Since(start).Seconds())
	}
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (a *App) authenticated(r *http.Request) bool {
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if len(header) <= len(prefix) || header[:len(prefix)] != prefix {
		return false
	}
	provided := sha256.Sum256([]byte(header[len(prefix):]))
	expected := sha256.Sum256([]byte(a.apiKey))
	return a.apiKey != "" && subtle.ConstantTimeCompare(
		provided[:], expected[:],
	) == 1
}

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", measured("/healthz",
		func(w http.ResponseWriter, _ *http.Request) {
			respond(w, http.StatusOK, map[string]string{"status": "ok"})
		},
	))

	mux.HandleFunc("GET /readyz", measured("/readyz",
		func(w http.ResponseWriter, r *http.Request) {
			if a.db == nil {
				respond(w, http.StatusServiceUnavailable,
					map[string]string{"error": "database unavailable"})
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := a.db.Ping(ctx); err != nil {
				respond(w, http.StatusServiceUnavailable,
					map[string]string{"error": "database unavailable"})
				return
			}
			if a.broker == nil || a.broker.IsClosed() {
				respond(w, http.StatusServiceUnavailable,
					map[string]string{"error": "message broker unavailable"})
				return
			}
			respond(w, http.StatusOK, map[string]string{"status": "ready"})
		},
	))

	mux.HandleFunc("POST /v1/reports", measured("/v1/reports",
		a.createReport))
	mux.HandleFunc("GET /v1/reports/{id}", measured("/v1/reports/{id}",
		a.getReport))
	mux.HandleFunc("GET /v1/indicators/world-bank/{country}",
		measured("/v1/indicators/world-bank/{country}", a.getWorldBankIndicator))

	// Bind this endpoint only behind a trusted network boundary in production.
	mux.Handle("GET /metrics", promhttp.Handler())
	return mux
}

func (a *App) createReport(w http.ResponseWriter, r *http.Request) {
	if !a.authenticated(r) {
		respond(w, http.StatusUnauthorized,
			map[string]string{"error": "unauthorized"})
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if !keyRE.MatchString(key) {
		respond(w, http.StatusBadRequest,
			map[string]string{"error": "invalid Idempotency-Key"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	var input Input
	if err := decoder.Decode(&input); err != nil {
		respond(w, http.StatusBadRequest,
			map[string]string{"error": "invalid JSON request"})
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		respond(w, http.StatusBadRequest,
			map[string]string{"error": "expected exactly one JSON object"})
		return
	}
	if err := input.Validate(time.Now()); err != nil {
		respond(w, http.StatusBadRequest,
			map[string]string{"error": err.Error()})
		return
	}
	if a.db == nil {
		respond(w, http.StatusServiceUnavailable,
			map[string]string{"error": "database unavailable"})
		return
	}

	payload, err := json.Marshal(input)
	if err != nil {
		respond(w, http.StatusInternalServerError,
			map[string]string{"error": "request encoding failed"})
		return
	}
	digest := sha256.Sum256(payload)
	hash := hex.EncodeToString(digest[:])

	randomID := make([]byte, 16)
	if _, err := rand.Read(randomID); err != nil {
		respond(w, http.StatusInternalServerError,
			map[string]string{"error": "ID generation failed"})
		return
	}
	id := hex.EncodeToString(randomID)

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	tx, err := a.db.Begin(ctx)
	if err != nil {
		slog.Error("report transaction failed", "error", err)
		respond(w, http.StatusServiceUnavailable,
			map[string]string{"error": "database unavailable"})
		return
	}
	defer tx.Rollback(ctx)

	err = tx.QueryRow(ctx, `
        INSERT INTO reports (id, idempotency_key, request_hash, input, status)
        VALUES ($1, $2, $3, $4, 'queued')
        ON CONFLICT (idempotency_key) DO NOTHING
        RETURNING id
    `, id, key, hash, payload).Scan(&id)

	if errors.Is(err, pgx.ErrNoRows) {
		var existingHash, status string
		err = tx.QueryRow(ctx, `
			SELECT id, request_hash, status
			FROM reports WHERE idempotency_key = $1
		`, key).Scan(&id, &existingHash, &status)
		if err != nil {
			slog.Error("idempotency lookup failed", "error", err)
			respond(w, http.StatusServiceUnavailable,
				map[string]string{"error": "database unavailable"})
			return
		}
		if existingHash != hash {
			respond(w, http.StatusConflict,
				map[string]string{"error": "key reused with different input"})
			return
		}
		if err := tx.Commit(ctx); err != nil {
			slog.Error("idempotency transaction failed", "error", err)
			respond(w, http.StatusServiceUnavailable,
				map[string]string{"error": "database unavailable"})
			return
		}
		w.Header().Set("Location", "/v1/reports/"+id)
		respond(w, http.StatusAccepted,
			map[string]string{"id": id, "status": status})
		return
	}
	if err != nil {
		slog.Error("report insert failed", "error", err)
		respond(w, http.StatusServiceUnavailable,
			map[string]string{"error": "database unavailable"})
		return
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO report_outbox (report_id, event_type)
		VALUES ($1, 'report.requested')
	`, id)
	if err != nil {
		slog.Error("report outbox insert failed", "error", err)
		respond(w, http.StatusServiceUnavailable,
			map[string]string{"error": "database unavailable"})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("report transaction commit failed", "error", err)
		respond(w, http.StatusServiceUnavailable,
			map[string]string{"error": "database unavailable"})
		return
	}

	w.Header().Set("Location", "/v1/reports/"+id)
	respond(w, http.StatusAccepted,
		map[string]string{"id": id, "status": "queued"})
}

func (a *App) getReport(w http.ResponseWriter, r *http.Request) {
	if !a.authenticated(r) {
		respond(w, http.StatusUnauthorized,
			map[string]string{"error": "unauthorized"})
		return
	}
	id := r.PathValue("id")
	if !idRE.MatchString(id) {
		respond(w, http.StatusNotFound,
			map[string]string{"error": "not found"})
		return
	}
	if a.db == nil {
		respond(w, http.StatusServiceUnavailable,
			map[string]string{"error": "database unavailable"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var status string
	var result []byte
	err := a.db.QueryRow(ctx, `
		SELECT status, result FROM reports WHERE id = $1
	`, id).Scan(&status, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		respond(w, http.StatusNotFound,
			map[string]string{"error": "not found"})
		return
	}
	if err != nil {
		slog.Error("report lookup failed", "error", err)
		respond(w, http.StatusServiceUnavailable,
			map[string]string{"error": "database unavailable"})
		return
	}

	respond(w, http.StatusOK, struct {
		ID     string          `json:"id"`
		Status string          `json:"status"`
		Result json.RawMessage `json:"result,omitempty"`
	}{
		ID: id, Status: status, Result: result,
	})
}

func (a *App) getWorldBankIndicator(w http.ResponseWriter, r *http.Request) {
	if !a.authenticated(r) {
		respond(w, http.StatusUnauthorized,
			map[string]string{"error": "unauthorized"})
		return
	}
	country := r.PathValue("country")
	if !worldBankCountryRE.MatchString(country) {
		respond(w, http.StatusBadRequest,
			map[string]string{"error": "country must be a two-letter uppercase ISO code"})
		return
	}
	if a.db == nil {
		respond(w, http.StatusServiceUnavailable,
			map[string]string{"error": "database unavailable"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	var observation WorldBankObservation
	err := a.db.QueryRow(ctx, `
		SELECT country_code, country_iso3, indicator, observation_year,
		       value::text, unit, source_url, retrieved_at
		FROM world_bank_observations
		WHERE country_code = $1 AND indicator = $2
		  AND retrieved_at > now() - interval '24 hours'
		ORDER BY observation_year DESC
		LIMIT 1
	`, country, worldBankGDPGrowthIndicator).Scan(
		&observation.CountryCode, &observation.CountryISO3,
		&observation.Indicator, &observation.Year, &observation.Value,
		&observation.Unit, &observation.SourceURL, &observation.RetrievedAt,
	)
	if err == nil {
		respond(w, http.StatusOK, map[string]any{
			"data":         observation,
			"quality_note": "Macroeconomic context only; not a company dividend history or forecast.",
			"cached":       true,
		})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		slog.Error("World Bank cache lookup failed", "country", country, "error", err)
		respond(w, http.StatusServiceUnavailable,
			map[string]string{"error": "database unavailable"})
		return
	}

	client := a.worldBank
	if client == nil {
		client = NewWorldBankClient()
	}
	observation, err = client.LatestGDPGrowth(ctx, country)
	if err != nil {
		slog.Error("World Bank request failed", "country", country, "error", err)
		respond(w, http.StatusBadGateway,
			map[string]string{"error": "public data provider unavailable"})
		return
	}
	_, err = a.db.Exec(ctx, `
		INSERT INTO world_bank_observations (
		    country_code, country_iso3, indicator, observation_year,
		    value, unit, source_url, retrieved_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (country_code, indicator, observation_year)
		DO UPDATE SET country_iso3 = EXCLUDED.country_iso3,
		              value = EXCLUDED.value,
		              unit = EXCLUDED.unit,
		              source_url = EXCLUDED.source_url,
		              retrieved_at = EXCLUDED.retrieved_at
	`, observation.CountryCode, observation.CountryISO3, observation.Indicator,
		observation.Year, observation.Value, observation.Unit,
		observation.SourceURL, observation.RetrievedAt)
	if err != nil {
		slog.Error("World Bank observation persistence failed", "country", country, "error", err)
		respond(w, http.StatusServiceUnavailable,
			map[string]string{"error": "data persistence unavailable"})
		return
	}
	respond(w, http.StatusOK, map[string]any{
		"data":         observation,
		"quality_note": "Macroeconomic context only; not a company dividend history or forecast.",
		"cached":       false,
	})
}

func (a *App) ProcessOne(ctx context.Context) (bool, error) {
	if a.db == nil {
		return false, errors.New("database unavailable")
	}
	var id string
	err := a.db.QueryRow(ctx, `
		SELECT id FROM reports
		WHERE status = 'queued'
		ORDER BY created_at, id
		LIMIT 1
	`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return a.ProcessReport(ctx, id)
}

func (a *App) ProcessReport(ctx context.Context, id string) (bool, error) {
	if a.db == nil {
		return false, errors.New("database unavailable")
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	var payload []byte
	var status string
	err = tx.QueryRow(ctx, `
		SELECT input, status FROM reports WHERE id = $1 FOR UPDATE
	`, id).Scan(&payload, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if status == "done" {
		return false, nil
	}
	if status == "failed" {
		return false, &PermanentError{
			err: fmt.Errorf("report %s was previously marked failed", id),
		}
	}

	var input Input
	if err := json.Unmarshal(payload, &input); err != nil {
		permanent := &PermanentError{err: fmt.Errorf("decode report %s: %w", id, err)}
		if _, updateErr := tx.Exec(ctx, `
			UPDATE reports
			SET status = 'failed', last_error = $2, updated_at = now()
			WHERE id = $1
		`, id, permanent.Error()); updateErr != nil {
			return false, updateErr
		}
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
		processed.WithLabelValues("failed").Inc()
		return false, permanent
	}
	result, err := Calculate(input, time.Now())
	if err != nil {
		permanent := &PermanentError{err: fmt.Errorf("calculate report %s: %w", id, err)}
		if _, updateErr := tx.Exec(ctx, `
			UPDATE reports
			SET status = 'failed', last_error = $2, updated_at = now()
			WHERE id = $1
		`, id, permanent.Error()); updateErr != nil {
			return false, updateErr
		}
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
		processed.WithLabelValues("failed").Inc()
		return false, permanent
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return false, err
	}

	_, err = tx.Exec(ctx, `
		UPDATE reports
		SET result = $2, status = 'done', attempts = attempts + 1,
		    last_error = NULL, updated_at = now()
		WHERE id = $1 AND status = 'queued'
	`, id, encoded)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	processed.WithLabelValues("done").Inc()
	return true, nil
}

func (a *App) recordFailure(
	ctx context.Context,
	id string,
	cause error,
	final bool,
) error {
	status := "queued"
	if final {
		status = "failed"
	}
	result, err := a.db.Exec(ctx, `
		UPDATE reports
		SET attempts = attempts + 1, last_error = $2,
		    status = $3, updated_at = now()
		WHERE id = $1 AND status = 'queued'
	`, id, cause.Error(), status)
	if err != nil {
		return err
	}
	if final && result.RowsAffected() > 0 {
		processed.WithLabelValues("failed").Inc()
	}
	return nil
}

func (a *App) updateQueueMetrics(ctx context.Context) error {
	var depth float64
	var oldestAge float64
	err := a.db.QueryRow(ctx, `
		SELECT count(*)::float8,
		       COALESCE(EXTRACT(EPOCH FROM (now() - min(created_at))), 0)::float8
		FROM reports
		WHERE status = 'queued'
	`).Scan(&depth, &oldestAge)
	if err != nil {
		return err
	}
	reportQueueDepth.Set(depth)
	reportQueueOldestAge.Set(oldestAge)
	return nil
}

func main() {
	databaseURL := os.Getenv("DATABASE_URL")
	amqpURL := os.Getenv("AMQP_URL")
	apiKey := os.Getenv("API_KEY")
	if databaseURL == "" || amqpURL == "" {
		slog.Error("DATABASE_URL and AMQP_URL are required")
		os.Exit(1)
	}

	mode := os.Getenv("MODE")
	if mode == "" {
		mode = "all"
	}
	if mode != "all" && mode != "api" && mode != "worker" {
		slog.Error("MODE must be all, api, or worker")
		os.Exit(1)
	}
	if mode != "worker" && len(apiKey) < 32 {
		slog.Error("API_KEY (at least 32 characters) is required for API mode")
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(
		context.Background(), syscall.SIGINT, syscall.SIGTERM,
	)
	defer stop()

	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		slog.Error("invalid database configuration", "error", err)
		os.Exit(1)
	}
	defer db.Close()
	if err := db.Ping(ctx); err != nil {
		slog.Error("database unavailable", "error", err)
		os.Exit(1)
	}
	broker, err := ConnectBroker(amqpURL)
	if err != nil {
		slog.Error("message broker unavailable", "error", err)
		os.Exit(1)
	}
	defer broker.Close()
	app := &App{
		db:        db,
		apiKey:    apiKey,
		broker:    broker,
		worldBank: NewWorldBankClient(),
	}
	go func() {
		select {
		case closeErr, ok := <-broker.Closed():
			if ctx.Err() == nil {
				if ok && closeErr != nil {
					slog.Error("RabbitMQ connection closed", "error", closeErr)
				} else {
					slog.Error("RabbitMQ connection closed")
				}
				stop()
			}
		case <-ctx.Done():
		}
	}()

	if mode == "all" || mode == "api" {
		go func() {
			app.relayOutbox(ctx, broker)
		}()
	}

	var metricsServer *http.Server
	if mode == "all" || mode == "worker" {
		metricsAddr := os.Getenv("METRICS_ADDR")
		if metricsAddr == "" {
			metricsAddr = ":9091"
		}
		metricsMux := http.NewServeMux()
		metricsMux.Handle("GET /metrics", promhttp.Handler())
		metricsMux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
			respond(w, http.StatusOK, map[string]string{"status": "ok"})
		})
		metricsServer = &http.Server{
			Addr:              metricsAddr,
			Handler:           metricsMux,
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			slog.Info("worker metrics server starting", "address", metricsAddr)
			if err := metricsServer.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				slog.Error("worker metrics server failed", "error", err)
				stop()
			}
		}()
		go func() {
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()
			for ctx.Err() == nil {
				metricCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				if err := app.updateQueueMetrics(metricCtx); err != nil && ctx.Err() == nil {
					slog.Error("queue metrics update failed", "error", err)
				}
				cancel()
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
		go func() {
			if err := broker.RunWorker(ctx, app); err != nil && ctx.Err() == nil {
				slog.Error("RabbitMQ worker stopped", "error", err)
				stop()
			}
		}()
	}

	var server *http.Server
	if mode != "worker" {
		addr := os.Getenv("HTTP_ADDR")
		if addr == "" {
			addr = ":8080"
		}
		server = &http.Server{
			Addr:              addr,
			Handler:           app.Handler(),
			ReadHeaderTimeout: 5 * time.Second,
		}

		go func() {
			slog.Info("HTTP server starting", "address", addr)
			if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				slog.Error("HTTP server failed", "error", err)
				stop()
			}
		}()
	}

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(
		context.Background(), 10*time.Second,
	)
	defer cancel()
	if server != nil {
		if err := server.Shutdown(shutdownCtx); err != nil {
			slog.Error("HTTP shutdown failed", "error", err)
		}
	}
	if metricsServer != nil {
		if err := metricsServer.Shutdown(shutdownCtx); err != nil {
			slog.Error("worker metrics shutdown failed", "error", err)
		}
	}
}
