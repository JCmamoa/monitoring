# Operations runbook

## Logs and first checks

The Go API, outbox relay and workers emit structured `slog` records to
stdout/stderr; they do not write application log files. In Compose, Docker keeps
the container logs. Start with:

```sh
docker compose ps
docker compose logs --since=15m api worker
docker compose logs --since=15m db rabbitmq prometheus grafana
```

On Kubernetes, inspect container stdout/stderr with the cluster's log collector
(`kubectl logs` is the immediate diagnostic source). Never put API keys,
database URLs or user portfolio payloads into logs.

## Metrics and alert triage

| Signal | Meaning | Initial action |
|---|---|---|
| `up{job="dividend-api"}` | API scrape/availability | Check API logs, `/healthz`, DB and broker connectivity |
| `up{job="dividend-workers"}` | Worker metrics listener | Check worker process, RabbitMQ, and `METRICS_ADDR=:9091` |
| `report_queue_depth` | Reports in queued state | Compare queue age and RabbitMQ ready/unacked counts |
| `report_queue_oldest_age_seconds` | Oldest queued report age | Check consumers, worker errors, broker connection and DB locks |
| `reports_processed_total{outcome="failed"}` | Permanently failed reports | Inspect report errors and the dead-letter queue |
| `report_outbox_publish_total{outcome="failure"}` | Outbox could not publish | Check broker health, credentials, network and outbox SQL errors |
| `http_request_duration_seconds` | API latency by route/status | Separate DB/provider latency and check saturation |

Prometheus UI is at `http://localhost:9090`; Grafana is at
`http://localhost:3000`. RabbitMQ management is at `http://localhost:15672`.
Credentials come from the local `.env`, not this document.

## Common incidents

### API or worker cannot connect to PostgreSQL

1. Check `docker compose ps db` and `docker compose logs --since=10m db`.
2. Verify `DATABASE_URL` host/port and that the DB health check is passing.
3. Check active connections and disk space before restarting anything.
4. Restore DB reachability, then let Compose restart the service. Confirm
   `/readyz` and worker metrics return.
5. Do not delete the database volume as a troubleshooting shortcut.

### Outbox backlog grows / RabbitMQ is unavailable

1. Check RabbitMQ health/logs and credentials:
   `docker compose logs --since=10m rabbitmq api`.
2. Check `report_outbox_publish_total` and pending rows:
   `SELECT count(*) FROM report_outbox WHERE published_at IS NULL;`
3. Restore broker connectivity and confirm durable queues/exchanges still
   exist. The relay retries with increasing delay.
4. Verify the backlog drains and publisher failures stop increasing.

### Reports remain queued or enter the dead-letter queue

1. Compare `report_queue_depth`, oldest age, and RabbitMQ ready/unacked counts.
2. Inspect worker logs and database lock/connection pressure.
3. Inspect the `reports.dead` queue in RabbitMQ management. Messages contain a
   report ID and failure metadata; do not replay them blindly.
4. Correct the underlying defect, validate the report row and input, then
   perform a reviewed, auditable replay. Do not manually set report status to
   `done`.

### World Bank endpoint returns 502

1. Check API logs for `World Bank request failed`, then test outbound HTTPS and
   `https://api.worldbank.org`.
2. Confirm the country is ISO alpha-2 uppercase and that the indicator has a
   non-null observation.
3. Retry after provider recovery. The endpoint does not fabricate a fallback
   observation; existing cache entries are reused only while fresh.

### Prometheus shows missing worker metrics

1. Verify worker is running and bound to `METRICS_ADDR` (default `:9091`).
2. Check `http://worker:9091/healthz` from the Prometheus network context.
3. Inspect Prometheus Targets for `dividend-workers`; its scrape port is 9091.

## Safe recovery principles

- Preserve PostgreSQL and Grafana volumes during diagnosis.
- Scale workers only after confirming DB connection capacity and broker health.
- Keep report state and RabbitMQ dead-letter messages for investigation until
  an approved retention policy exists.
- Record incident timeline, affected report IDs (not their sensitive inputs),
  remediation, and follow-up tests.
