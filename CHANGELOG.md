# Changelog

All notable changes to Dividend Platform are documented here.

## [0.2.0] - 2026-12-10

### Added
- RabbitMQ durable queues, publisher confirms, delayed retries, dead-letter
  routing, and a PostgreSQL transactional outbox.
- World Bank GDP growth context endpoint with provenance and a 24-hour cache.
- Queue/outbox Prometheus metrics, worker scrape endpoint, alerts, and a
  provisioned Grafana dashboard.
- Integration coverage for report submission, worker processing, RabbitMQ
  delivery, and World Bank cache persistence.
- Architecture documentation, ADRs, runbooks, CI, and GitHub contribution
  templates.

### Fixed
- Container build now uses the Go version required by `go.mod`.
- Worker Prometheus scrape target and queue alert expressions now correspond to
  metrics emitted by the application.

## [0.1.0] - Initial baseline

- Go REST API for idempotent report creation and retrieval.
- PostgreSQL persistence and a basic report calculation worker.
- Initial unit/integration tests and Prometheus/Compose configuration.

The initial baseline was already present when this changelog was created; its
original release date and source revision were not available.
