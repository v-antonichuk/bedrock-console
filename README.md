# Bedrock Console

A small web UI for a [Bedrock](https://github.com/v-antonichuk/berock) homelab node: ZFS pools and datasets, SMB and NFS shares, disk health, server statistics and the k3s cluster, on one page per topic. It is a single Go binary with no JavaScript framework and no database.

**v0.6 manages datasets, NAS users and apps: an app store built on the TrueNAS and Unraid catalogs, and any public chart.** Everything else is still read-only and changes through Ansible in the bedrock repo. Shares and snapshot policies come next, following bedrock ADR 0005: the Console owns those objects, Ansible keeps the platform.

## What it shows

| Page | Contents | Source |
|---|---|---|
| Overview | Uptime, CPU, load, memory, ZFS ARC, 24-hour charts, pool health and scrub age, SMART status, temperature and NVMe wear, Docker container states, cluster and Argo CD summary, Prometheus targets that are down | Prometheus on `127.0.0.1:9090`, `zpool`, Kubernetes API |
| Storage | Pools and all datasets with usage, compression, quotas, snapshot counts and mountpoints. Docker layer datasets are hidden. New dataset, edit (compression, record size, atime, quota) and delete, where the helper's policy allows | `zpool`, `zfs`, the helper |
| Shares | Effective Samba shares and active NFS exports | `testparm -s`, `/var/lib/nfs/etab` |
| Users | NAS users (Samba logins, uid range from the policy): create, set password, enable/disable, delete. No shell or home folder; the password goes to `smbpasswd` on stdin and never into logs | the helper (`/etc/passwd`, `pdbedit`) |
| App store (Apps → Discover) | The TrueNAS apps catalog (stable and community trains) and the Unraid Community Applications feed (Docker templates; ADR 0005), filterable by catalog, with icons, screenshots, readme and categories. Install and Configure through a form: image and tag, port, user, env, ZFS volumes with sizes, read-only or read-write NAS media share, public address, memory limit. Ten apps have tested Bedrock recipes; other single-container apps get a form worked out from their TrueNAS template; apps that need the Docker socket, devices, host network, several containers and so on are shown with the reason. Installs use the bjw-s `app-template` chart. See [ADR 0004](docs/adr/0004-app-store.md) | the TrueNAS catalog and the Unraid feed on GitHub, their images proxied by the Console |
| Apps | Chart repositories (HTTPS Helm or OCI), chart search and versions, deploy with values, edit (version, values), refresh, delete. Each app is an Argo CD Application in `catalog_namespace` deploying into `app-<name>` | Kubernetes API (Applications, one ConfigMap), the chart sources over HTTPS |
| Cluster | Nodes, Argo CD applications, pods with readiness and restarts, links to Argo CD and Headlamp | Kubernetes API with a read-only token |

When a source cannot be read, the page says so in a red box instead of showing blanks.

## How it runs

The bedrock `console` Ansible role installs a pinned release (SHA256-checked), creates the unprivileged `console` user, writes `/etc/bedrock-console/config.json`, generates the admin password into `/root/.bedrock-secrets/console-admin` and opens port 8443 to the LAN only. The Console:

- runs as a normal user: reading ZFS works through `/dev/zfs`
- sends every change to `bedrock-console helper`, a root service on `/run/bedrock-console/helper.sock` that accepts only the `console` user and re-checks each request against its own policy: allowed pools, datasets Ansible owns (never edited or deleted), reserved subtrees such as the container engine and backup replicas (never touched), permission presets and property allowlists. Deleting refuses a dataset with children or one that is shared over SMB or NFS, and needs the name typed and the snapshot count confirmed. See [ADR 0002](docs/adr/0002-privileged-helper.md)
- deploys apps by writing Argo CD Applications into one namespace, which the bedrock `catalog` AppProject fences into `app-*` namespaces with Pod Security baseline and ClusterIP-only services. See [ADR 0003](docs/adr/0003-catalog-apps.md)
- reads the TrueNAS and Unraid catalogs and their images over HTTPS (allowlisted hosts, type-checked) and serves the images itself, so the page CSP keeps `img-src 'self'`
- serves HTTPS itself on the LAN address, so it keeps working when k3s is down; the certificate file is reloaded when Ansible renews it
- uses one admin account (argon2id hash), 12-hour sessions in memory, `Secure`/`HttpOnly`/`SameSite=Strict` cookies, CSRF tokens, Go's `http.CrossOriginProtection` on every POST and a 15-minute lockout after 5 failed logins
- sends a strict Content-Security-Policy (no inline scripts or styles), HSTS and `frame-ancestors 'none'`
- draws charts as server-side SVG; the only script refreshes the page content every 30 seconds while the tab is visible

## Commands

```
bedrock-console serve -config /etc/bedrock-console/config.json
bedrock-console helper -policy /etc/bedrock-console/helper.json   # root only
bedrock-console hash-password < password-file   # prints an argon2id hash; the password is read from stdin
bedrock-console version
```

## Development

Needs Go (version in `go.mod`).

```
make lint test build    # gofmt, go vet, tests with the race detector, local binary
make release-dist       # linux-amd64 tarball and sha256sums.txt in dist/
```

Tests replay real output captured on a Bedrock node (`internal/source/testdata`, `internal/web/testdata`), with LAN addresses replaced by documentation ranges. The web tests log in and click through every page over real HTTPS with the full middleware chain.

Releases: push a `vX.Y.Z` tag. The release workflow runs the tests, builds the tarball and publishes it with `sha256sums.txt`; then pin the version and SHA256 in bedrock's `inventory/group_vars/all/versions.yml`.

See [CHANGELOG.md](CHANGELOG.md), [TROUBLESHOOTING.md](TROUBLESHOOTING.md) and [docs/adr](docs/adr).
