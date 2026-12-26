# Compose Workflow, Audit & Efficiency Tools

## Co-Editing Compose and `.env`

After selecting a project under **Compose Management**, you can edit both `docker-compose.yml` and the project-level `.env`:

- **Two-file workflow**: switch between the Compose file and `.env` while keeping unsaved drafts, with confirmation prompts when switching files or projects.
- **Atomic least-privilege writes**: `.env` is always written atomically with `0600` permissions (temp file + `fsync` + rename) so secrets stay unreadable to other local users.
- **ETag optimistic locking**: reads and saves carry a file revision (`ETag` / `X-Compose-Revision`), and saves validate the baseline via `If-Match`, tolerating weak `W/"..."` validators or stripped headers from gzip reverse proxies and CDNs (with a JSON revision field as fallback). If another editor changed the file, the API returns `412` and your draft is preserved instead of silently overwriting.
- **Disconnect-safe Compose actions**: start / stop / restart / pull actions are decoupled from the HTTP connection, so refreshing or briefly losing connection can recover the result through status polling; unconfirmed saves prompt you to copy the draft and verify.

### YAML Validation & Masked Preview

- **Real-time YAML syntax checks**: `docker-compose.yml` is parsed as you edit, surfacing YAML syntax errors and common problems such as an invalid root document or missing `services`.
- **Undefined variable warnings**: scans `${VAR}` interpolations against the project `.env`, warns about variables without defaults that are not defined in `.env`, and reports referenced variables.
- **Secret-masked preview**: a masked preview mode replaces values of keys containing `PASS`, `SECRET`, `TOKEN`, `KEY`, `AUTH`, `CREDENTIAL`, and similar segments with `••••••••`, making screenshots and screen sharing safer.

## SQLite Operation Audit Log

- Mutating requests (`POST` / `PUT` / `DELETE` / `PATCH`) are automatically recorded in the local SQLite `audit_logs` table, rolling to retain the latest **1,000 rows**.
- Entries include actor, source (panel / agent), node, resource type, target, action, success or failure, and timestamp. **Request bodies and secrets such as passwords and tokens are never stored**; targets come only from allowlisted parameters and are truncated.
- Coverage includes **local Master mutations and mutations proxied to Worker nodes**; unauthenticated 401 probes and audit endpoints themselves are skipped to prevent noise.
- Open it from the top-right user menu → **Operation Audit Log** (also in the mobile drawer), or choose **Open audit log** in the command palette. The dialog supports resource and status filters, search across actor / node / target / action, refresh, and clear (with confirmation).

## Global Command Palette `Ctrl+K` / `Cmd+K`

- Press `Ctrl+K` (`Cmd+K` on macOS) on any page, or click the top **Search…** button, to open the command palette.
- Search across **pages, containers, Compose projects, cluster nodes, and quick actions** (toggle theme, switch language, open audit log, open settings, check for updates).
- Matches titles, subtitles, and keywords with space-separated multi-token queries. Selecting a container jumps to its logs, selecting a Compose project opens it, and selecting a node switches the current node (offline nodes show their status and stay disabled).
- Navigate with arrow keys, execute with `Enter`, and close with `Esc`.
