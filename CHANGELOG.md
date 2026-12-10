# Changelog

## [v0.1.1] - 10 Dec 2026

### Fixed
- Browser logins refused with "cross-origin request refused": `Referrer-Policy: no-referrer` makes browsers send `Origin: null` on same-origin posts; now `same-origin`, and CSRF origin checks use Go's `http.CrossOriginProtection` (`Sec-Fetch-Site`)

## [v0.1.0] - 10 Dec 2026

### Added
- Read-only pages: Overview, Storage, Shares, Cluster
- Sources: `zpool`/`zfs` CLI, `testparm`, NFS export table, Prometheus HTTP API, Kubernetes REST with a read-only token
- Login: one admin (argon2id), in-memory sessions, CSRF tokens, Origin check, lockout after 5 failures
- HTTPS with certificate reload, strict CSP and security headers
- Server-side SVG charts (CPU, memory, network, 24 h)
- `hash-password` and `version` commands
- CI (gofmt, vet, race tests, build) and tag-driven release with `sha256sums.txt`
