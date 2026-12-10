# Changes go through a root helper on a Unix socket

Users want to create, edit and delete datasets from the Console (bedrock ADR 0005). The web process faces the LAN and must stay unprivileged.

Decision: `bedrock-console helper` runs as root under its own systemd unit and listens on `/run/bedrock-console/helper.sock` (0660, group `console`). It serves only the uid in its policy (checked with `SO_PEERCRED`), one JSON request per connection, one operation at a time, from a fixed list: `policy`, `dataset.create`, `dataset.update`, `dataset.usage`, `dataset.destroy`. It re-validates every request against `/etc/bedrock-console/helper.json` (written by Ansible): allowed pools, Ansible-owned datasets (no edit or delete, children allowed), reserved subtrees (nothing), permission presets, property allowlists, and strict JSON with unknown fields refused. Commands run as argv, never through a shell. Delete refuses datasets with children or under an SMB/NFS share, and requires the user to confirm the exact snapshot count. Every change is logged by both processes. ZFS is the state for datasets; no separate state file.

Rejected: sudo rules for the web user (argument validation in sudoers is weak); running the web process as root; mount-namespace sandboxing of the helper (`ProtectSystem`, `PrivateTmp` and similar): datasets it mounts would not appear on the host.

Consequences: a compromised web process can do only what the policy allows, which includes deleting user datasets; the typed-name confirmation is a UI guard, not a security boundary. New operations (shares, NAS users, snapshot policies) extend the same list.
