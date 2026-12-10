# ADR 0003: Transparent scenario calculations and source provenance

- **Status:** Accepted
- **Date:** 2026-12-10

## Context

Public macroeconomic datasets are not equivalent to issuer dividend histories.
Blending them into a dividend-growth estimate without a defensible model would
misrepresent the evidence.

## Decision

Keep the current calculation an explicit constant-growth scenario based on
caller-supplied dividend and growth assumptions. Store source labels and
observation dates with report inputs. Expose World Bank GDP growth as a separate,
provenance-preserving contextual indicator; never substitute it for
company-level dividend data or forecast growth.

## Consequences

- Calculations remain deterministic and auditable, with caveats included in
  report results.
- Reports do not claim empirical validity or guaranteed dividends.
- A production investment product must choose a licensed issuer/dividend feed,
  implement corporate-action handling, and validate forecasts against backtests
  before describing outputs as expected returns.

## Alternatives considered

- Treat country GDP growth as dividend growth: rejected as an unsupported
  inference.
- Add Kaggle data immediately: deferred because license, data lineage,
  freshness and schema differ by dataset and must be reviewed individually.
