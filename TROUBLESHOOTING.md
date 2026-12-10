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
