# Security policy

## Supported deployment

The repository is a development/prototype baseline. Do not expose the sample
Compose stack directly to the public internet. Use private networking, TLS,
managed secrets, least-privilege identities, rate limits and a production
security review before handling real portfolios.

## Reporting a vulnerability

Please do not publish exploit details in a public issue. Use GitHub's private
security advisory/reporting feature for this repository. If private reporting
is unavailable, contact the repository maintainers privately before disclosure.
Include affected versions, impact and a safe reproduction summary; do not
include real credentials or customer data.

## Security controls and remaining work

Current controls include bearer-key authentication for report/data endpoints,
constant-time key comparison, strict JSON decoding, request size limits,
parameterized SQL, idempotency, loopback-only local ports, non-root container
execution, read-only application containers and dropped Linux capabilities.

Production work still required includes key rotation and per-client identity,
TLS, secret-manager integration, rate limiting, audit policy, dependency/image
scanning, database backup encryption, broker ACLs and security testing.
