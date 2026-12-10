# Architecture and trade-offs

## Scope

The system accepts report inputs through a Go REST API, persists jobs in
PostgreSQL, asynchronously distributes report IDs through RabbitMQ, calculates
constant-growth scenarios in workers, and persists the resulting JSON. The API
also retrieves and caches one World Bank country-level GDP growth indicator for
macroeconomic context.

PostgreSQL is the system of record. RabbitMQ is a delivery mechanism, not the
authoritative source of report state. Report projections use integer minor
currency units; intermediate arithmetic uses rational numbers and rounds
half-up at each projected year.

## Component diagram

See [system-architecture.mmd](diagrams/system-architecture.mmd) for the source
diagram. The central flow is:

1. API validates input, creates a report and `report_outbox` event in one DB
   transaction.
2. An outbox relay locks an unpublished event with `SKIP LOCKED`, publishes a
   persistent message, waits for publisher confirmation, then marks the row
   published.
3. RabbitMQ delivers the report ID to one worker. The worker locks the report,
   skips already completed/failed work, computes the result and commits the
   state before acknowledging.
4. A transient failure is re-published to a 5-second retry queue; after five
   deliveries it is routed to `reports.dead`. Deterministic invalid persisted
   data is marked failed and dead-lettered immediately.
5. Prometheus scrapes API and worker metrics; Grafana provisions Prometheus and
   the application dashboard.

Delivery is **at least once**. If the relay publishes and crashes before the
outbox commit, a duplicate message is possible. The database status lock makes
processing idempotent. Exactly-once delivery is not claimed.

## Data and trust boundaries

- `/v1/reports` is authenticated with a shared bearer key and accepts
  user-supplied or synthetic assumptions. An idempotency key prevents duplicate
  reports from retried client submissions.
- `/v1/indicators/world-bank/{country}` accepts an ISO alpha-2 country code,
  requests World Bank indicator `NY.GDP.MKTP.KD.ZG`, and persists the
  observation year, value, country codes, indicator, source URL and retrieval
  timestamp. Successful responses are cached for 24 hours.
- The World Bank value is **contextual macroeconomic data**. It is not treated
  as historical dividends, a stock return, or a dividend-growth input.
- External HTTP requests have a five-second timeout and a one-megabyte response
  limit. Provider failure is surfaced as `502`; it is not silently replaced
  with synthetic data.
- Metrics are intended for a trusted monitoring network. The local Compose
  ports bind to loopback; production ingress and metrics access controls remain
  the deployer's responsibility.

## PostgreSQL and query strategy

PostgreSQL is selected for JSONB report payloads/results, transactional
outbox/report writes, `FOR UPDATE SKIP LOCKED` work claiming, partial queue
indexes, and mature operational tooling. Current query paths are:

- Idempotency lookup through the unique `reports.idempotency_key` index.
- Worker report lookup through the primary key and row-level lock.
- Queue metrics with an aggregate over `status = 'queued'`.
- Outbox relay ordered by `(next_attempt_at, id)` using a partial index on
  unpublished rows.
- World Bank cache reads by `(country_code, indicator, observation_year DESC)`.

Before production scale-up, capture `EXPLAIN (ANALYZE, BUFFERS)` on realistic
volumes, track table/index bloat and queue age, define retention/partitioning,
and benchmark concurrent API submissions and workers. The current Compose
migration service replays numbered SQL files at startup; adopt a migration
ledger/tool and a controlled rollback policy before production use.

## Trade-offs

| Decision | Benefits | Costs / alternatives |
|---|---|---|
| RabbitMQ + PostgreSQL outbox | Durable broker, independent worker scaling, atomic report/event persistence | Extra service; duplicate publish is possible; Kafka or NATS were alternatives |
| PostgreSQL system of record | Strong constraints/transactions, JSONB, mature SQL/indexing | No MySQL support; database capacity and failover require operations |
| Constant-growth report model | Deterministic, transparent, testable arithmetic | Not a valuation model; assumptions are not validated against market history |
| World Bank GDP growth context | Public, no API credential, stable country-level context | Not an issuer/dividend feed; annual macro data is coarse and may be revised |
| Prometheus + Grafana local | Open, reproducible monitoring and alerting | Datadog/New Relic exporters are not bundled; integrate through a secured OTel Collector or vendor agent |

## Deployment shape

Compose runs one API, one worker, PostgreSQL, RabbitMQ, Prometheus and Grafana.
API and worker are separate processes and can be scaled independently. Starter
Kubernetes Deployments, Services, CPU-based HPAs, PodDisruptionBudgets,
resource requests/limits, probes, and a migration Job are included under
`deploy/kubernetes`. Before production use, configure immutable image references,
network policies, secret management, persistent storage, TLS, backups, and
controlled rolling schema migrations. Worker scaling currently uses CPU rather
than queue depth/age and must account for database connection capacity.

## Limitations

- No company-level dividend history, corporate actions, asset master, portfolio
  accounting, exchange calendar, FX, tax, fee or currency conversion integration.
- No source quality scoring beyond provenance, observation year/value, null
  filtering and a freshness cache. There is no independent cross-source
  reconciliation.
- No data import for Kaggle or Data.gov yet. Each dataset requires explicit
  license, schema, freshness and quality evaluation.
- Shared API key authentication is suitable only for a trusted prototype;
  production needs user/client identity, rotation, rate limits and authorization.
- Broker/database HA, restore drills, retention, alert delivery routing and
  vendor APM are infrastructure responsibilities not provisioned here.
- No load, failover, disaster-recovery or cross-region performance SLO has been
  measured. Do not claim production readiness until these are tested.
