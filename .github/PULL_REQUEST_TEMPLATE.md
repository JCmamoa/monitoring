## Summary

<!-- What changed and why? Link the issue. -->

## Validation

- [ ] `gofmt -w .`
- [ ] `go test ./...`
- [ ] `go test -race ./...` (or explain why not run)
- [ ] `go vet ./...`
- [ ] `docker compose config --quiet`
- [ ] Integration tests with PostgreSQL/RabbitMQ (or explain skipped tiers)

## Security review

- [ ] No secrets, tokens, personal or portfolio data added to code, logs, or fixtures.
- [ ] Authentication, authorization, input validation, and error handling reviewed.
- [ ] SQL remains parameterized; migrations preserve existing data.
- [ ] Dependencies and container changes reviewed for security impact.

## Operational review

- [ ] Metrics, alerts, logs, and runbooks updated where behavior changed.
- [ ] Queue retries, duplicate delivery, and dead-letter behavior considered.
- [ ] Environment variables and deployment requirements documented.
- [ ] `CHANGELOG.md` updated for user-visible changes.

## Limitations / rollout

<!-- Data quality, backwards compatibility, rollout, rollback, and known gaps. -->
