# Changelog

## [v0.6.2] - 11 Dec 2026

### Fixed
- Unraid apps with PUID/PGID (linuxserver, hotio and other s6 images) looped on "unable to set supplementary group list" and never served: they now get the baseline capabilities CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID to drop to 568 and the media group

## [v0.6.1] - 11 Dec 2026

### Security
- SVG images are accepted only from TrueNAS's media host; GitHub, imgur and jsDelivr serve raster images only (SVG can carry script; about 140 Unraid icons are dropped)

## [v0.6.0] - 11 Dec 2026

### Added
- App store: Unraid Community Applications as a second catalog (about 3,200 installable Docker templates), catalog filter, maintainer and pulls on each app; ADR 0005
- Unraid templates translate to the install form: appdata → ZFS volumes, shares → NAS media mount, variables → environment (PUID/PGID/UMASK set for Bedrock), supported Docker options kept, the rest block or warn
- Catalogs load in the background at startup; a failing catalog is reported while the other stays usable

### Security
- Image proxy allows GitHub raw files, GitHub user images, imgur and jsDelivr besides TrueNAS's media host, with per-host path rules, and refuses files that are not the image type their extension claims

## [v0.5.0] - 11 Dec 2026

### Added
- App store (Apps → Discover): TrueNAS catalog apps with icons, screenshots, readme, categories and search; ADR 0004
- Install and Configure forms for single-container apps: image, tag, port, user, env, ZFS volumes, NAS media share (ro/rw), public address, memory limit; installs use the bjw-s `app-template` chart
- Ten tested Bedrock recipes (jellyfin, sonarr, radarr, lidarr, prowlarr, qbittorrent, navidrome, actual-budget, uptime-kuma, vaultwarden)
- Apps that cannot run under Pod Security baseline or need several containers are listed with the reason
- Config options `apps_domain`, `nfs_server`, `media_export`, `media_gid`, `timezone`, `app_template_version`

### Security
- Catalog images are proxied from `media.sys.truenas.net` only (https, fixed path pattern, 5 MiB limit, sandbox CSP)
- Store pods drop all capabilities, add only baseline ones, run with `allowPrivilegeEscalation: false` and RuntimeDefault seccomp

## [v0.4.1] - 10 Dec 2026

### Security
- Chart fetches connect to public addresses only: private, CGNAT, pod/service and IPv4-mapped loopback addresses are refused after DNS resolution (was: loopback and link-local only)
- Registry tag pages must stay on the registry's host

## [v0.4.0] - 10 Dec 2026

### Added
- Apps page: chart repositories (HTTPS Helm index or `oci://` registry path), chart search, version list, default values, deploy, edit (version, values), refresh and delete; ADR 0003
- Apps are Argo CD Applications in `catalog_namespace` (project `catalog`, destination `app-<name>`, automated sync with prune and self-heal, Pod Security baseline labels)
- `catalog_namespace` config option; empty turns the Apps page off
- Chart fetches: HTTPS only, loopback and link-local addresses refused, size limits, anonymous registry tokens, paged tag lists

## [v0.3.0] - 10 Dec 2026

### Added
- Users page: NAS users (Samba logins) with create, password, enable/disable and delete
- Helper operations `user.list`, `user.create`, `user.password`, `user.enable`, `user.delete`; only uids in the policy range (`user_uid_min`..`user_uid_max`), primary group `user_group`, no shell or home
- Samba passwords go to `smbpasswd` on stdin only; helper logs redact password fields
- Optional uid on create, to reclaim files from an old system (e.g. TrueNAS uid 3000)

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
