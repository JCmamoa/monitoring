# ADR 0002: PostgreSQL as the system of record

- **Status:** Accepted
- **Date:** 2026-12-10

## Context

The platform needs transactional report/idempotency state, a durable outbox,
queue claiming and provenance-rich external observations.

## Decision

Use PostgreSQL for report state, outbox events and World Bank observations.
Use JSONB for versioned input/result payloads, constraints for report status,
unique indexes for idempotency, and partial indexes for pending work.

## Consequences

- Report state and outbox intent share one atomic transaction.
- PostgreSQL-specific JSONB, `SKIP LOCKED`, partial indexes and `ON CONFLICT`
  are used; MySQL compatibility is not promised.
- Query plans must be measured on realistic workloads before production
  capacity is sized.
- Compose runs the numbered SQL files through a migration service on startup.
  The files are written to be re-runnable, but this is not a migration ledger;
  production deployments need version tracking and a reviewed rollout/rollback
  process.

## Alternatives considered

- MySQL: viable relational alternative, but would require changing JSON, locking
  and migration syntax and was not selected for this implementation.
- Separate data warehouse: useful for historical analytics at scale, but report
  transactional state does not belong in an analytical warehouse.
