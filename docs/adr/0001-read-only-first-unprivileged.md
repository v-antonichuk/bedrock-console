# v0.1 is read-only and runs without root

Bedrock ADR 0005 gives the Console ownership of user objects (datasets, shares, NAS users, snapshot policies), with root work behind a privileged helper. Shipping writes and the helper at once would put the riskiest code first.

Decision: v0.1 only reads. Every source works unprivileged (`/dev/zfs` reads, `testparm`, the NFS export table, Prometheus on localhost, a read-only Kubernetes token), so the service runs as an ordinary user with systemd sandboxing. It serves HTTPS on the LAN itself instead of behind Traefik, so it stays usable when k3s is down. Dependencies: the Go standard library plus `golang.org/x/crypto` (argon2id); charts are server-side SVG and the cluster client is plain REST (no client-go). Rejected: client-go (large, unnecessary for three list calls), a JavaScript chart library (needs vendoring and loosens nothing useful), sitting behind Traefik (fails with the cluster).

Consequences: write features arrive with the privileged helper over a Unix socket and its own ADR. Sessions live in memory, so a restart logs out; acceptable for one admin.
