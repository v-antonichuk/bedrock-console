# Troubleshooting

## Problem: a page shows "Some data could not be read"
**Symptom**: red box listing one or more sources.
**Cause**: the named source failed: Prometheus down, `zfs`/`zpool` error, missing token file, cluster unreachable.
**Fix**: `journalctl -u bedrock-console` shows the same errors. Check `systemctl status prometheus`, `k3s kubectl get node`, and that `/etc/bedrock-console/k8s-token` exists; then run `make apply` in bedrock.

## Problem: login says "Too many failed attempts"
**Symptom**: HTTP 429 even with the right password.
**Cause**: 5 failed logins from the same address start a 15-minute lockout (in memory).
**Fix**: wait 15 minutes, or `sudo systemctl restart bedrock-console` (also ends all sessions).

## Problem: login says "Login is misconfigured"
**Symptom**: HTTP 500 on every login.
**Cause**: the Console cannot read `admin_hash_file`.
**Fix**: run the bedrock `console` role again; it recreates the hash from `/root/.bedrock-secrets/console-admin`.

## Problem: Cluster page says "cluster access is not configured"
**Symptom**: no nodes or pods.
**Cause**: `kube_api` is empty because k3s was down when the role ran.
**Fix**: start k3s, then `make apply` in bedrock.

## Problem: the browser warns about the certificate
**Symptom**: "not private" warning on `https://console.bedrock.<domain>:8443`.
**Cause**: the certificate comes from Bedrock's own CA, which the browser does not trust yet, or the name does not resolve to the Node.
**Fix**: import `bedrock-ca.crt` as in bedrock's `docs/runbooks/cluster-access.md`, and add the wildcard DNS record (or an `/etc/hosts` line).

## Problem: login fails with "cross-origin request refused"
**Symptom**: HTTP 403 on submitting the login form in a browser (v0.1.0 only).
**Cause**: `Referrer-Policy: no-referrer` makes browsers send `Origin: null` on same-origin form posts; the hand-written Origin check rejected it. curl tests set a real Origin, so they missed it.
**Fix**: v0.1.1 sends `Referrer-Policy: same-origin` and uses `http.CrossOriginProtection` (`Sec-Fetch-Site`). Tests now post the headers a browser sends.

## Problem: Discover page shows "app store unavailable"
**Symptom**: Apps → Discover shows a red box instead of the catalog.
**Cause**: the Console cannot fetch `raw.githubusercontent.com` (no internet, DNS, or GitHub rate limit). After a failure it waits 2 minutes before retrying; a cached catalog is kept for 6 hours and shown stale on errors.
**Fix**: check `journalctl -u bedrock-console`; `curl -sI https://raw.githubusercontent.com/truenas/apps/master/catalog.json` from the node.

## Problem: Configure says the app was "edited by hand"
**Symptom**: Configure on a store app returns 422.
**Cause**: Edit values removes the `bedrock.io/store-spec` annotation; the form can no longer describe the app.
**Fix**: keep editing values by hand, or delete and reinstall the app from Discover (volumes on `bedrock-zfs` are deleted with it).

## Problem: an Unraid app installs but its web page is empty or refuses the connection
**Symptom**: the pod runs; `https://<app>.bedrock.<domain>` shows a Traefik error.
**Cause**: the template's web port is not the one the app listens on, or the app serves HTTPS itself (the store warns about this).
**Fix**: Configure → Container details → set the right port; for HTTPS-only apps, use a TrueNAS or chart install instead.

## Problem: an Unraid app logs "s6-applyuidgid: fatal: unable to set supplementary group list"
**Symptom**: Argo CD shows the app Synced and Healthy, the pod is Running, but its address answers 502.
**Cause**: the image starts as root and switches to PUID:PGID, which needs SETUID/SETGID; Console before v0.6.2 dropped every capability.
**Fix**: Console v0.6.2 adds the five baseline capabilities s6 needs. Apps installed earlier: delete and install again, or open Configure and save.
