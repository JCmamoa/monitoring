# ADR 0001: RabbitMQ with a PostgreSQL transactional outbox

- **Status:** Accepted
- **Date:** 2026-12-10

## Context

The API must persist a report and reliably schedule asynchronous work. Writing
to PostgreSQL and publishing directly to a broker creates a dual-write failure:
either the report exists without a message or the message refers to a rolled
back report.

## Decision

PostgreSQL remains the source of truth. The API inserts the report and its
outbox event in one transaction. A relay publishes persistent RabbitMQ messages
with publisher confirms, then marks each outbox event published. Workers consume
with manual acknowledgements, process the report transactionally, and are
idempotent for duplicate deliveries. Transient errors pass through a delayed
retry queue; deterministic invalid payloads and exhausted retries go to a
dead-letter queue.

## Consequences

- Report persistence and event intent are atomic.
- The relay and workers can run as multiple replicas using row locks and
  `SKIP LOCKED`.
- Publication remains at-least-once: a crash after publish confirmation but
  before recording the outbox commit can duplicate delivery.
- RabbitMQ becomes an operational dependency. Production needs durable
  deployment, monitoring, credentials, TLS and restore/replay procedures.
- PostgreSQL polling adds bounded relay latency and query load; monitor the
  outbox backlog and benchmark before increasing scale.

## Alternatives considered

- Direct publish after DB commit: rejected because a crash can lose a job.
- PostgreSQL polling as the only queue: simpler locally, but does not meet the
  selected broker-based decoupling requirement.
- Kafka: strong event-stream/replay model, but higher operational and
  application complexity for this single-work-queue workload.
- NATS JetStream: viable durable alternative, but RabbitMQ routing, retry and
  dead-letter semantics fit this task more directly.
