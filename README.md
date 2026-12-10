# Dividend Platform

Dividend Platform is a Go REST service and worker for asynchronous dividend
scenario reports. It stores report state in PostgreSQL, publishes durable jobs
through RabbitMQ using a transactional outbox, and exposes Prometheus metrics.
The local environment runs on Debian or another Docker Compose host and can be
developed from VS Code.

> **Scope and investment risk:** this is a software demonstration, not financial
> advice. A report projects user-supplied dividend inputs with constant growth.
> Dividends are not guaranteed. The World Bank integration supplies
> macroeconomic context only; it is not a source of company dividend data.

## What is implemented

- Go 1.26 REST API with bearer-key authentication, request validation and
  idempotent report creation.
- PostgreSQL persistence and a transactional outbox.
- Durable RabbitMQ work, independently scalable workers, bounded retries and a
  dead-letter queue.
- Exact integer/minor-unit projection arithmetic and explicit data-quality
  warnings.
- World Bank GDP growth indicator retrieval, provenance, PostgreSQL caching and
  provider timeouts.
- Prometheus API/worker metrics, alert rules and a provisioned Grafana
  dashboard.
- Docker Compose, database migrations, unit and opt-in real-service integration
  tests, and GitHub Actions CI.

## Architecture

```mermaid
flowchart LR
    Client[REST client] --> API[Go API]
    API -->|transaction: report + outbox| PG[(PostgreSQL)]
    PG --> Relay[Outbox relay]
    Relay -->|publisher confirm| MQ[(RabbitMQ)]
    MQ --> Worker[Go workers]
    Worker -->|claim and save result| PG
    API -->|GDP growth indicator| WB[World Bank Open Data]
    WB -->|provenance and 24h cache| PG
    API --> Prom[Prometheus]
    Worker --> Prom
    Prom --> Grafana[Grafana]
```

The report row and outbox event commit together. The relay publishes a
persistent message and marks the outbox row only after a RabbitMQ publisher
confirmation. A crash between those steps may publish a duplicate; report
processing is idempotent, so workers safely acknowledge duplicate deliveries.
Transient failures are retried with a delay and eventually moved to the
`reports.dead` queue.

See [the architecture notes](docs/architecture.md), [the system diagram](docs/diagrams/system-architecture.mmd),
and [the ADRs](docs/adr/).

## Quick start

Prerequisites: Go 1.26+, Docker Engine with Compose v2, and (for editing) VS
Code. The app does not require Node.js.

1. Copy `.env.example` to `.env` **only if you do not already have a `.env`**.
   Set distinct random values for `API_KEY`, `POSTGRES_PASSWORD`,
   `GRAFANA_PASSWORD`, and `RABBITMQ_PASSWORD`. RabbitMQ passwords used in
   `AMQP_URL` must be URL-safe (`A-Z`, `a-z`, digits, `.`, `_`, `-`).
2. Start the stack:

   ```sh
   docker compose up --build
   ```

3. Check readiness and the provisioned tools:

   - API: <http://localhost:8080/healthz> and <http://localhost:8080/readyz>
   - Prometheus: <http://localhost:9090>
   - Grafana: <http://localhost:3000> (`admin` / `GRAFANA_PASSWORD`)
   - RabbitMQ management: <http://localhost:15672> (`RABBITMQ_USER` /
     `RABBITMQ_PASSWORD`)

   All published service ports bind to loopback. `docker compose logs -f api
   worker` streams application logs to the terminal.

### Submit and retrieve a report

```sh
export API_KEY='replace-with-your-local-api-key'
curl -sS -X POST http://localhost:8080/v1/reports \
  -H "Authorization: Bearer $API_KEY" \
  -H 'Idempotency-Key: demo-report-0001' \
  -H 'Content-Type: application/json' \
  -d '{
    "country":"USA",
    "currency":"USD",
    "shares":100,
    "annual_dividend_minor":200,
    "growth_bps":500,
    "years":3,
    "as_of":"2026-01-01",
    "source":"synthetic"
  }'

curl -sS http://localhost:8080/v1/reports/REPORT_ID \
  -H "Authorization: Bearer $API_KEY"
```

The create call returns `202 Accepted` and a report ID. Poll `GET` until the
status is `done` or `failed`. Reusing an idempotency key with changed input
returns `409 Conflict`.

### Public macroeconomic context

`GET /v1/indicators/world-bank/{ISO_ALPHA2}` fetches the latest non-null
World Bank GDP growth observation (indicator `NY.GDP.MKTP.KD.ZG`), stores its
source URL and retrieval time, and reuses the cached observation for 24 hours.
For example:

```sh
curl -sS http://localhost:8080/v1/indicators/world-bank/US \
  -H "Authorization: Bearer $API_KEY"
```

The response clearly labels this as macroeconomic context, not a dividend
history or forecast. Provider failures return `502`; database/cache failures
return `503`.

## Development and tests

```sh
go test ./...
go test -race ./...
go vet ./...
docker compose config --quiet
docker compose build
```

Unit tests do not require services. To run integration tests against real
PostgreSQL and RabbitMQ, first start the stack and create an isolated test
database:

```sh
docker compose up -d db rabbitmq
docker compose exec db createdb -U platform platform_test
```

Set `TEST_DATABASE_URL` to the `platform_test` database and `TEST_AMQP_URL` to
the local RabbitMQ URL, then run:

```sh
TEST_DATABASE_URL='postgres://platform:URL_SAFE_PASSWORD@127.0.0.1:5433/platform_test?sslmode=disable' \
TEST_AMQP_URL='amqp://platform:URL_SAFE_PASSWORD@127.0.0.1:5672/' \
go test -v ./...
```

The test harness verifies the database name before applying migrations. Do not
point `TEST_DATABASE_URL` at a development or production database.

For local Go development without rebuilding the image, start `db` and
`rabbitmq`, set `DATABASE_URL`, `AMQP_URL`, and `API_KEY`, then run
`go run .`. Set `MODE=worker` in another terminal for an independent worker;
the Compose stack already runs API and worker separately.

## Configuration

| Variable | Required | Purpose |
|---|---:|---|
| `DATABASE_URL` | Yes | PostgreSQL connection string |
| `AMQP_URL` | Yes | RabbitMQ connection string |
| `API_KEY` | API/all modes | Bearer key; minimum 32 characters |
| `MODE` | No | `api`, `worker`, or `all` (default `all`) |
| `HTTP_ADDR` | No | API listener (default `:8080`) |
| `METRICS_ADDR` | No | Worker metrics listener (default `:9091`) |
| `POSTGRES_PASSWORD` | Compose | Local PostgreSQL password |
| `RABBITMQ_USER` | Compose | RabbitMQ user (default `platform`) |
| `RABBITMQ_PASSWORD` | Compose | RabbitMQ password (local fallback is development-only) |
| `GRAFANA_PASSWORD` | Compose | Grafana admin password |
| `DD_API_KEY` / `DD_SITE` | Datadog profile | Credentials and site for the optional metrics exporter |
| `NEW_RELIC_LICENSE_KEY` / `NEW_RELIC_OTLP_ENDPOINT` | New Relic profile | Credentials and OTLP endpoint for the optional metrics exporter |

Never commit `.env` or production credentials. In production, use a secret
manager, TLS for database/broker connections, and a private network/ingress.
The local Compose file deliberately binds management and API ports to loopback.

## Observability and operations

Applications write structured `slog` records to stdout/stderr. Read them with
`docker compose logs --since=15m api worker`. Prometheus metrics are available
at `/metrics` on the API and worker metrics listener. Key signals include:

- `http_request_duration_seconds` (API latency and status)
- `report_queue_depth` and `report_queue_oldest_age_seconds`
- `reports_processed_total{outcome=...}`
- `report_outbox_publish_total{outcome=...}`
- Prometheus `up` for `dividend-api` and `dividend-workers`

See [the runbook](docs/runbooks/production.md) for alert response, log commands,
and recovery procedures. Optional Compose profiles scrape the API and worker
Prometheus endpoints and export metrics to either vendor:

```sh
docker compose --profile datadog up -d datadog-otel
docker compose --profile newrelic up -d newrelic-otel
```

Set the corresponding credentials in `.env` first. The integrations export
metrics only; logs/traces and production Collector hardening are not configured.

Starter Kubernetes Deployments, Services, HPAs, PodDisruptionBudgets and a
migration Job are in [deploy/kubernetes](deploy/kubernetes/README.md). They use
externally managed PostgreSQL and RabbitMQ; they are templates, not a fully
provisioned production cluster.

## Data, limitations, and next steps

- The World Bank is the implemented public source, and only for country-level
  GDP growth context. It does not publish company dividends.
- No stock exchange, corporate-action, pricing, FX, or licensed company
  dividend feed is integrated. Real investment reports need a selected,
  legally usable market-data provider and source-specific validation.
- The projection assumes a constant annual growth rate supplied by the caller;
  it does not estimate or validate future dividend growth.
- PostgreSQL is the only supported database. MySQL compatibility is not
  implemented or tested.
- RabbitMQ and the outbox provide durable delivery with at-least-once semantics,
  not exactly-once delivery. Database failover, broker clustering, backups,
  retention, production secrets/TLS, and vendor monitoring remain deployment
  work. Kubernetes manifests and CPU-based autoscaling are starter templates;
  they require environment-specific configuration and queue-aware scaling.
- Kaggle datasets require dataset-specific licensing, freshness, and schema
  review before they can be used in a financial product.

Review [known trade-offs and limitations](docs/architecture.md#limitations),
[the changelog](CHANGELOG.md), and [the security policy](SECURITY.md).
