# Contributing

## Development checks

Run before opening a pull request:

```sh
gofmt -w .
go test ./...
go test -race ./...
go vet ./...
docker compose config --quiet
docker compose build
```

For integration tests, configure isolated `TEST_DATABASE_URL` and
`TEST_AMQP_URL`. The test harness refuses to migrate a database unless its name
is exactly `platform_test`.

## Pull request process

1. Open a focused pull request with user impact, implementation notes, and
   evidence.
2. Link the related issue and update `CHANGELOG.md` for user-visible changes.
3. Request an independent review from a maintainer.
4. Resolve all blocking comments and wait for CI before merge.
5. Do not merge while security, data correctness, migration, or validation
   concerns remain unresolved.

## Review checklist

- API compatibility, authentication, idempotency, and error responses reviewed.
- SQL uses parameters; migrations are forward-safe and preserve existing data.
- Queue processing is idempotent; retries and dead-letter behavior are explicit.
- Financial values preserve currency/minor-unit semantics and source provenance.
- Tests cover the changed behavior and failure paths.
- Logs and metrics do not disclose secrets or portfolio payloads.
- Documentation, operational alerts, and limitations are current.
