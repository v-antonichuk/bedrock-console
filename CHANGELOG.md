# Changelog

## [v0.2.0] - 10 Dec 2026

### Added
- Privileged helper (`bedrock-console helper`, root, Unix socket, `SO_PEERCRED`, policy file); ADR 0002
- Storage: create datasets (parent, name, permission preset, compression, record size, atime, quota), edit properties, delete with typed confirmation
- Delete refuses datasets with children or under an SMB/NFS share; snapshot count must be confirmed
- `helper_socket` config option; empty keeps the Console read-only

### Changed
- Forms are not auto-refreshed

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
