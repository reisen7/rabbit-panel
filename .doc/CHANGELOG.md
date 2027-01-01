# Changelog

## v2.3.16 (2027-01-01)

### New Features

- **Host Resource & Worker Offline Alerts**: Extended real-time alert rules in Notification Settings with opt-in host CPU, memory, and disk usage thresholds (`1–100%`), configurable sustain duration (`1–60` minutes) to filter transient spikes, `5%` recovery hysteresis, per-(node, metric) cooldown isolation, and periodic Worker offline/online notifications. Reuses Showdoc and Webhook async delivery channels with downstream queue-admission tracking and SQLite alert history badges (preserving legacy name-only container alert diagnosis while hiding container-only actions for host/node alerts).
- **TOTP Two-Factor Authentication (2FA)**: Added standards-compliant RFC 6238 TOTP authentication with local QR code enrollment, AES-256-GCM secret encryption at rest (fail-safe `.totp_secret_key`), atomic `totp_last_step` replay protection, 8 one-time bcrypt-hashed recovery codes with copy/download and regeneration, single-use opaque server-side login challenges (5-minute TTL, 5-failure lockout, invalidated on password change or 2FA disable), Worker-node authentication route isolation (HTTP 403 defense-in-depth), a two-step login UI with recovery-code support, and an account **Two-Factor Auth** dialog in the user menu and mobile drawer.
- **Cross-Node Port Map**: Added `GET /api/containers/ports` (proxied to Workers) and `GET /api/containers/all/ports` (concurrent Master aggregation with authoritative node stamping and offline/older-Worker graceful degradation), paired with a **Port Map** dialog accessible from `/containers` and `Ctrl+K` featuring Current/All-Nodes switching, public-exposure (`0.0.0.0` / `::`) and port-conflict highlights, click-to-locate container navigation, and a **Find Next Free Port** helper with one-click copy.

## v2.3.15 (2027-01-01)

### New Features

- **Container Image Update Check & One-Click Smooth Upgrade**: Added `GET /api/containers/updates` and `POST /api/containers/upgrade` backed by Docker Engine native `DistributionInspect` (inheriting daemon proxy, CA certs, and mirror settings) with fail-closed Docker Hub mirror credential isolation, `library/*`-only `docker.1ms.run` connectivity-timeout fallback, multi-arch platform digest matching, containerd local-image skip detection, immutable `ExpectedImageID` / repo-digest verification, and panel self-container protection (`409`). Added inline update badges and confirm-gated upgrade controls on `/containers`.
- **24-Hour Host Resource Metrics History**: Added a rolling SQLite `system_metrics` collector (30s interval) and `GET /api/system/stats/history` (`1h` / `6h` / `24h` downsampling with Master→Worker proxy routing), paired with a Dashboard `live` / `1h` / `6h` / `24h` resource trend chart featuring numeric-timestamp label formatting and HTML-escaped tooltips.
- **Compose Aggregated Project Logs**: Added streaming `GET /api/compose/logs` SSE and a **Project Logs** dialog with service filtering, search, level pills with counts, follow/full modes, timestamps, ANSI colorization, 2,000-line / 2 MiB retention budgets, truncation indicators, export, and read-only AI diagnosis with per-service stream PEM redaction.
- **Docker Disk Usage Analysis & Build Cache Prune**: Added `GET /api/docker/disk-usage` and `POST /api/docker/build-cache/prune` (allowlisted in Master→Worker proxy) plus a Dashboard **Disk Usage** card showing deduplicated image/container/volume/build-cache usage, mixed-image reclaimable space estimates, prominent dangling vs full cache prune controls, and a BuildKit non-dangling cache guidance toast.
- **Image Detail / Layers & Container Top Processes**: Added `GET /api/images/inspect` with a tabbed Image Detail & Layers dialog on `/images`, and `GET /api/containers/processes` with a lazy-loaded **Processes** tab inside Container Config.

### Fixes & Improvements

- **Container Recreation, Upgrade & Shutdown Reliability (`#19`)**: Prevented rollback from restarting the original container while a replacement may still be running, reconciled ambiguous or externally renamed replacements via unique operation labels (fail-closed on listing errors), acquired canonical full-ID recreation guards before snapshotting config (covering legacy update/rename handlers and local AI agent mutations), verified resolved image IDs across all recreation modes, guarded nil `ContainerJSONBase` responses, and drained in-flight recreations completely before closing SQLite and Docker on shutdown with bounded image-inspect timeouts.
- **Data Integrity, TLS & File Safety**: Rejected partial external TLS cert/key pairs without overwriting and staged atomic replacements with rollback; hardened SSH host-key initialization (fail-safe `0700`/`0600` exclusive creation) and bounded SFTP reads; preserved file permissions and UID/GID on container text edits while rejecting non-regular targets; serialized Docker `daemon.json` and `~/.docker/config.json` writes as atomic replacements that refuse to wipe corrupt JSON; enforced JSON `overwrite: boolean` conflict protection (`409 file_exists`) with canonical ID locking and staged atomic no-replace container uploads, backed by overwrite confirmation dialogs in both container and SSH file explorers.
- **Secret Redaction & Export Hardening**: Unified client/server redaction for structured JSON argv, quoted `flag=value` tokens with spaces, punctuation-leading passwords, Redis/Valkey CLI `-a` flags, attached `-H` headers, shell-concatenated auth fragments, YAML `<<` merge-key healthcheck/environment blocks (including numeric scalar passwords), and malformed `.env` quoted continuations. Masked CLI secrets and HTTP auth headers across Compose and `docker run` exports (including split `entrypoint` + `cmd`), and prevented credential leaks on logout.
- **Multi-Node & UI Safety**: Froze target nodes in `DockerRunDialog` and image imports before the OS file picker to prevent Worker offline fallback from targeting Master; queued concurrent `useConfirm` prompts in FIFO order and cancelled all pending/queued confirms on logout, unmount, and background suppressed HTTP `401` responses; frozen SSH connection snapshots and binary UTF-8 terminal frames; added Compose `down` confirmation, stale-response guards in `FileExplorer`, dual-stack port deduplication, and sticky/collapsible Compose container cards.
- **Default Compose Filename & CI Stability**: Renamed `docker-compose.deploy.yml` to `docker-compose.yml` across deployment defaults and bilingual documentation, and stabilized Linux CI tests (`diagnosis.test.ts` warm-up, isolated Docker config temp dir, and localized SSH refusal assertion).

## v2.3.14 (2026-12-27)

### New Features

- **Compose `.env` Co-Editing & Real-Time YAML Validation**: Added a dual-tab `docker-compose.yml` / `.env` editor backed by `GET`/`POST /api/compose/env`, confined to the project directory via `os.OpenRoot` with `0600` atomic writes and ETag optimistic locking that distinguishes missing from empty `.env` files, alongside live YAML syntax and undefined `${VAR}` warnings with one-click jumps to `.env` and a secret-masked preview mode.
- **Read-Only Compose AI Generator & Failure AI Diagnosis**: Added `POST /api/agent/generate-compose` (single-turn, zero-tool, no chat history persistence, opt-in structurally sanitized YAML context and key-only `.env` context, with client and server credential guards) and a one-click read-only **AI Diagnose** action directly on Compose action output.
- **Global `Ctrl+K` / `Cmd+K` Command Palette**: Added instant fuzzy search and keyboard navigation across pages, containers, Compose projects (routed through guarded unsaved-change confirmation), cluster nodes, and quick actions.
- **Offline Docker Image Export (`save`) & Import (`load`)**: Added streaming `POST /api/images/export` (sanitized `.tar` downloads with interruption detection) and streaming multipart `POST /api/images/import` (2 GiB cap, zero full-archive RAM buffering) on `/images`.
- **One-Click Container Clone**: Prefills the Create Container dialog from live container inspect data with `-copy` naming, automatic host port clearing to avoid conflicts, preserved `:ro` read-only mounts, and frozen target-node routing in All-Nodes Overview.

### Fixes & Improvements

- **Container File & SFTP Path Hardening**: Enforced absolute path and single-segment filename validation, `--` option terminators (`ls`/`mkdir`/`rm`), tar traversal rejection, exact whitespace filename preservation (including `parseLsOutput`), dual-layer SFTP root-delete protection, and RFC 5987 download headers.
- **Boundary & Reliability Fixes (`#18`)**: Fixed >1 MiB binary file detection to preserve split multi-byte UTF-8 boundaries, recorded Master audit logs for proxied Worker mutations and `PATCH` toggles, guarded CPU `uint64` underflow and nil `HostConfig`, bounded WebSocket terminal resize (`1..1000`), guarded against JWTs missing `exp`, and removed redundant `AgentChat.vue` auto-scroll on input updates.
- **Docker / Compose Self-Update Safety**: Disabled unsupported in-panel self-update for Docker and Docker Compose deployments (`can_update=false`), hiding the broken **Update Now** button and showing clear host `docker compose pull && docker compose up -d` instructions.
- **Binary & Docker Image Slimming**: Built Go binaries with `-tags=nomsgpack` (~6.4 MB smaller), embedded IANA `time/tzdata` to remove the `tzdata` APK (~3 MB net savings), tightened `.dockerignore`, and enabled `gzip` level-9 layer compression in the release workflow.
- **UI Polish, Tests & Bilingual Docs**: Suppressed false syntax-error banners on empty Compose files, deduplicated dual-stack IPv4/IPv6 container ports, added icon-button `aria-label` attributes, expanded Go and Vitest test coverage, and synced Chinese/English VitePress documentation under `docs/`.

## v2.3.13 (2026-12-25)

### New Features

- **Container Logs Pro & Colored Log Highlighting**: Added ANSI 16/256/RGB and plain-text semantic color highlighting with XSS-safe cross-token search across container logs, Compose actions, and container creation streams. Upgraded the Container Logs dialog with quick level filter pills (`All` / `Error` / `Warn+` with full-buffer counts), ANSI-stripped `.log` plain-text export, a Docker timestamp toggle (`?timestamps=` with `X-Log-Timestamps` header and legacy Worker fallback), and a fullscreen modal toggle.
- **One-Click Read-Only AI Troubleshooting Diagnosis**: Added a dedicated read-only `POST /api/agent/diagnose` endpoint (single LLM stream call, zero tool execution, zero fallback commands, zero chat history persistence) with strict cross-language client/server secret redaction, whitelisted container/alert summaries, global agent coordination locking, and one-click **AI Diagnose** entry points in both Container Logs and Alert History (`#16`, `#17`).
- **Container Export to `docker-compose.yml` & `docker run`**: Added additive inspect `exportDetails`, a unified Compose YAML (`yaml` serialization with `$$` interpolation escaping) and POSIX-escaped `docker run` generator with default sensitive-value masking, and an atomic `POST /api/compose/create-exclusive` endpoint (`409 compose_project_exists`) to save exported configurations directly as new Compose projects on the target node without overwriting existing files.
- **Multi-Select Batch Container Operations**: Added page/row selection checkboxes and a sticky batch action bar on `/containers` (supporting both Current Node and All-Nodes Overview) for bulk Start, Stop, Restart, and Delete with bounded concurrency (`<= 4`), preflight + backend panel self-container protection (`409 panel_container_protected`), per-container failure/skip details, and a compact 1280×800 table layout.
- **Dashboard Resource Insights & Pure-Rule Health Audit**: Added a **Top 5 Resource Containers** card (`GET /api/containers/top` with a fixed 4-worker pool, 5s TTL cache, hard scan cap, CPU/Memory toggle, and click-to-jump links) and a zero-LLM **Security & Resource Health Audit** card (`GET /api/containers/audit`) checking publicly bound sensitive DB/cache ports, `--privileged` containers, missing memory limits, abnormal exits/OOM/restarts, and unused images, volumes, and stopped containers.
- **Lightweight SQLite Operation Audit Log**: Added rolling 1,000-row SQLite audit logging (`GET` / `DELETE /api/audit/logs`) recording secret-free route metadata (actor, source, node, resource, target, action, status) for mutating panel and agent operations, accessible from the user menu and mobile drawer.

### Fixes & Improvements

- **Disconnect-Safe Compose Actions (`#15`)**: Decoupled Compose `up`/`down`/`restart`/`pull` execution from HTTP disconnects with per-project concurrency locks, bounded UTF-8 tail buffers, and `GET /api/compose/action/status` polling recovery so refreshing or losing connection mid-restart no longer aborts the action.
- **Compose Save Proxy Compatibility (`#14`)**: Normalized weak ETags (`W/"..."`) and added an `X-Compose-Revision` header and JSON response revision field so saving Compose files behind gzip or CDN reverse proxies no longer triggers false HTTP 412 conflicts.
- **Update Modal & Stale Mirror Handling (`#13`)**: Truncated 40-character commit SHAs with full-value tooltips in the update modal/settings to prevent overlap, prioritized official release manifests over stale jsDelivr mirror responses within a grace window, and added automatic jsDelivr cache purging to the release workflow.
- **English Documentation Standardization**: Translated `AGENTS.md`, `.doc/CHANGELOG.md`, and the default `README.md` to English (with a matching `README.zh-CN.md`), and linked the online docs changelog directly to GitHub Releases.

## v2.3.12 (2026-12-21)

### New Features

- **All-Nodes Container Overview & Direct Alert Jump**: Added a Current Node / All Nodes view toggle on `/containers` backed by `GET /api/containers/all?with_meta=1`, supporting real-time filtering by node, status, image, and keyword, explicit banners for offline, Docker-unhealthy, or query-failed nodes, and per-row target-node routing for all container actions, logs, terminal, config, files, and visible-page stats. Alert history records now provide one-click jump actions to locate the target container or open its logs directly while cleaning up one-shot query parameters.
- **Healthcheck-Aware Container Recreation & Stability Window**: Recreating a running container now waits for the replacement's effective Docker `HEALTHCHECK` to become `healthy` (default 60s, configurable 1–120s) or observes a configurable stability window (default 3s, configurable 1–60s) when no healthcheck is defined. Container exit, restart, `unhealthy` status, or timeout triggers immediate rollback; original/backup and replacement containers are protected from concurrent actions and scheduled tasks during recreation, inherited old-image healthchecks are cleared when switching images, and older Workers remain compatible.

### Fixes & Improvements

- **Data Safety & Downtime Protection**: Made container files over 1 MiB or binary/non-UTF-8 read-only in the editor to prevent silent truncation, and eliminated cross-file read/write races; serialized container prune (including AI Agent prune) against container recreation so rollback backups cannot be removed; staged binary self-updates before stopping the service with automatic rollback and restart on any post-stop failure, along with active-task guards, cross-process locking, and stale-state recovery.
- **Backend Reliability & Multi-Node Scheduling**: Switched SFTP edit/upload to atomic same-directory temp writes with `Close()` error checks; unified `.yml`/`.yaml` path resolution and atomic writes across Compose read/save/revision/exec and AI Agent tools; deferred WeChat sync cursor commits until batch completion with persisted message-ID deduplication; decoupled Master alert delivery into per-channel bounded async queues so slow channels do not collide with Worker 8s timeouts; separated node heartbeat reachability from Docker health so unhealthy nodes are excluded from scheduling while preserving last valid metrics, and avoided querying local Docker twice in `/api/containers/all`.
- **Frontend UX, Polling & Layout**: Fixed one-beat search input lag across five resource pages, surfaced HTTP 400 container creation validation errors, fixed mobile concurrent action feedback and minimized-task node targeting, fixed SSH credential bleed and cancelled-connect WebSockets, surfaced offline logout failures, plugged node and WeChat QR polling leaks, and scoped container stats to the visible page with node-switch cancellation. Also fixed 1280×800 table horizontal overflows, `/docker-config` floating-button overlap, empty dropdown/loading placeholders, and stuck ignored-version banners after a prior failed update.

## v2.3.11 (2026-12-20)

### New Features

- **Generic Webhook Notification Channel**: Added a generic Webhook alert channel alongside Showdoc with custom HTTP methods, masked secret header storage/removal, JSON payload templates with Generic / WeCom / DingTalk / Feishu presets, independent channel testing, per-channel delivery history, and dial-time SSRF protection blocking loopback, metadata, and default private networks.
- **Node-Scoped Resource Pruning**: Added previewed prune workflows for images, containers, and networks with cache-bypassed refresh, per-node busy and error isolation, clear upgrade guidance on older Workers, and `dead` container status labeling and filtering.
- **Automatic Schedule Migration on Container Recreation**: After a container is successfully recreated via the panel, scheduled tasks and checks bound to that container on the same node atomically migrate to the new container ID and immediately wake the scheduler (skipped on failure or rollback).
- **SSH Known-Hosts Management**: Added a collapsible Known Hosts panel in the SSH dialog to view and reset pinned host fingerprints; terminals use WebSocket close code `4409` and SFTP uses structured error code `SSH_HOST_KEY_MISMATCH` so remote error text cannot spoof reset prompts.

### Fixes & Improvements

- **Docker Daemon Configuration**: Fixed `iptables: false` and `cgroupfs` persistence, preserved unmanaged `daemon.json` keys and extra `exec-opts` on save, guarded Worker views with a Master-only notice and quick switch-back action, and ensured Insecure Registries always load from Master.
- **Networks, Containers & Mobile Experience**: Fixed the empty `IPAM` column and English table overflow on `/networks`, restored new container ID logging in `Docker Run`, added Page Settings to the mobile drawer, and fixed confirm-dialog stacking, `/schedules?notify=1` deep links, and duplicate error toasts.
- **System Update UX**: Mounted a single `UpdateDialog` in `MainLayout`, disabled no-op buttons when no update is available, made Restore Notice reachable when a version is ignored, fixed minimize/restore across active stages, aligned Docker-mode actions, and surfaced real script failure details when Docker CLI is missing.
- **Multi-Node Backend APIs & Login Rate Limiting**: Fixed `POST /api/containers/schedule` forwarding to `/api/containers/run`, constraint filtering, and port/protocol parsing; implemented concurrent cross-node aggregation in `GET /api/containers/all`; raised login rate limit to 15/min with exact `Retry-After` seconds.
- **CI & Release Build Optimization**: Added GitHub Actions CI checks, consolidated router SSE headers and typed JSON response helpers, and sped up multi-arch Docker release builds by reusing pre-compiled binaries with BuildKit GHA caching.

## v2.3.10 (2026-12-19)

### Fixes & Improvements

- **CPU Monitoring Sampling**: Added a 1-second minimum sampling interval and minimum CPU-time delta threshold to instantaneous CPU sampling, eliminating false 100% spikes when concurrent polling fell inside a single tick.
- **Windows System Metrics**: Switched Windows CPU usage to instantaneous delta sampling to match Linux behavior, and rounded memory and disk usage percentages to one decimal place.
- **Release Workflow**: Automatically backfills GitHub Release notes from `.doc/CHANGELOG.md` when a release body is blank or contains only a comparison link.

## v2.3.9 (2026-12-17)

### New Features

- **Container Configuration Editor**: Edit images, port mappings, mounts, and environment variables. Preview changes beforehand to see which apply live and which require container recreation. If the replacement fails to start, the panel attempts to restore the original container.
- **Scheduled Tasks & Batch Checks**: Schedule container starts, stops, and restarts. Multi-select containers under "Schedules → Notifications → Scheduled Checks" to create batch status checks and view run history, while real-time alert rules continue controlling failure and recovery notifications.
- **SSH File Manager**: Copy, paste, or edit paths directly in the address bar and press Enter to navigate, plus a one-click button to jump to the parent directory.

### Fixes & Improvements

- **SSH Terminal**: Fixed a freeze that could occur when opening `vi` in the browser terminal.
- **Multi-Node Monitoring**: Dashboard and resource lists follow the active node, and stale monitoring metrics are clearly marked instead of appearing live.
- **Compose**: Added file-version checks before saving to prevent overwriting concurrent edits, preserved drafts on save failure, and isolated tasks per node.
- **Images & Volumes**: Reported gateway timeouts during image build or pull as unknown outcomes; added unused-volume preview per node with an option to include named volumes.
- **Sign-In**: Password-only login by default; after 3 consecutive wrong passwords from the same IP address, the next attempt requires an image CAPTCHA.

### Usage Notes

- Scheduled tasks and checks bind to container IDs—reselect targets after container recreation, and back up important data outside mounted volumes before recreating.

## v2.3.8 (2026-12-15)

### New Features

- **Real-Time Container Alert Engine**: Completed the notification binding workflow by subscribing to Docker `events` across Master and all Worker nodes (Workers report via v2 node auth to Master `POST /api/nodes/events`), supporting non-zero exits, OOM correlation, healthcheck failures, 5-minute restart storms, recovery notifications, cooldown deduplication, and expected-stop suppression for panel-initiated stops/restarts/removals.
- **Alert Push History**: Added the SQLite `notify_alerts` table (rolling retention of the latest 500 records), displayed at the bottom of the notification page with node details, delivery status, error messages, refresh, and clear actions.
- **Bilingual Official Documentation Site**: Added a VitePress-based bilingual website and documentation site under `docs/` (light/dark themes, local search, one-click install command switcher, and 9 lightbox screenshots), auto-deployed to GitHub Pages alongside `latest.json`.

### Security

- **Self-Update Chain Hardening**: Moved temporary update files and scripts out of `/tmp` into a private `0700` directory (`./data/update`); eliminated unquoted heredoc command injection; enforced SHA-256 and non-symlink ownership checks during both download and apply; enforced HTTPS and GitHub domain allowlists with no downgrade redirects; added optional Ed25519 offline manifest signature verification (`RABBIT_UPDATE_PUBLIC_KEY`).
- **AI Agent Permission & Boundary Hardening**: Required panel confirmation for `run_container`, `compose_up`, `start_container`, and `pull_image` (auto-rejected on non-interactive channels like WeChat) and included target node names on confirmation cards; blocked host path mounts, `--privileged`, `--cap-add`, `--network=host`, `--pid`, and `--mount` escape flags; added Compose path-traversal validation and untrusted tool-output boundaries.
- **Multi-Node Auth & SSRF Defense**: Upgraded node authentication to replay-resistant v2 HMAC-SHA256 bound to `(method, path, query)` plus one-time nonces; restricted Master read/ops endpoints to admin user authentication; prevented Workers from spoofing Master IDs or cross-node IDs; blocked loopback and cloud metadata endpoints (`169.254.169.254`, etc.) in `DialContext` against SSRF and DNS rebinding.
- **SSH Host Key Pinning (TOFU)**: Replaced `InsecureIgnoreHostKey` with SQLite-backed `ssh_known_hosts` pinning on first connection and blocking on key mismatch against MITM attacks, with APIs to inspect and reset known hosts.
- **Sensitive File Permissions**: Persisted `registries.json`, `agent.json`, `system_update.json`, `notify.json`, and `wechat.json` atomically (`tmp + fsync + rename`) with `0600` permissions, and tightened `auth.db` and its WAL files to `0600`.

### Performance & Reliability

- **Graceful Shutdown & Connection Reuse**: Unified shutdown lifecycle in `App` for HTTP servers, Worker heartbeats, container event watchers, WeChat polling (emitting `notifystop`), captcha/rate-limit cleaners, and SQLite/Docker clients; reused a singleton `http.Transport` pool across nodes; enabled SQLite `WAL`, `SetMaxOpenConns(1)`, `busy_timeout=5000`, and `synchronous=NORMAL`.
- **Low-Memory Streaming**: Streamed container logs line-by-line for both `follow=true` and `follow=false` using Docker's `stdcopy.StdCopy` demuxing, eliminating `tail=all` OOMs, >64 KB frame misalignment, and TTY garbling; added request body size limits (`413`) for container file uploads and saves.
- **Lower Monitoring & Multi-Node Overhead**: Switched Linux CPU sampling to two-point `/proc/stat` deltas (including `steal`) rounded to 1 decimal place and disk stats to `syscall.Statfs("/")` (no `df` subprocess fork); collected Worker heartbeat stats once per cycle with immediate re-registration on Master `404`; removed N+1 `ContainerList` calls from Compose listing; propagated `c.Request.Context()` and healthcheck timeouts across routes.
- **Concurrency & Leak Fixes**: Fixed concurrent map access in `FileRepository`, field writes under read lock and pointer escapes in `NodeService`, concurrent response writes and pipe waits in `handleContainerRunRaw`, lock ordering and single-flight races in `UpdateService`, FD leaks and malformed JSON loops in `ImagePull`, and bidirectional WebSocket close leaks in container terminals.

### Fixes & UX Improvements

- Fixed duplicate auth `401` errors on Worker write endpoints and `403` errors on cross-node container WebSocket terminals.
- Fixed container directory downloads returning only the first 0-byte tar header; switched to full streaming `.tar` archives.
- Unified frontend `vue-i18n` state and parameter interpolation (fixing 8 untranslated components and blank pagination totals); fixed header metrics freezing off the dashboard, SSH reconnect blank screens and stale WebSocket races, and SSE cross-chunk dropped events / unmount cancellation.
- Improved AI assistant status badges (Connected / Disabled / Unconfigured) with clearer guidance; reworked responsive topbar layout (`1024px`–`1920px+`) with zero overlap, and restored real memory/disk totals with 1-decimal dashboard gauges.

### Upgrade Notes

- **Upgrade Master and all Workers together to v2.3.8**: Node authentication upgraded to replay-resistant v2 request-bound tokens; mixing older and newer versions will break heartbeats and cross-node proxying.

## v2.3.7 (2026-12-04)

### Security

- **Removed Fixed Default Password `admin/admin`**: Fresh installs now generate a random 16-character initial password (~90 bits of entropy) for `admin`, log it on startup, and back it up to `./data/secrets.env` (`0600`) to avoid lockouts. First login still requires changing the password, after which the initial password is automatically removed from `secrets.env`.
- Added `ADMIN_PASSWORD` (minimum 8 characters) for automated deployments; when specified, no random password is generated, logged, or written to `secrets.env`.
- Treated `INITIAL_ADMIN_PASSWORD` in `secrets.env` as a one-time backup rather than an environment variable injected into the process.
- Worker nodes no longer create local admin accounts (panel authentication happens exclusively on Master).

### Fixes

- Fixed login CAPTCHA glyph rendering where `g/h/i/k` lacked definitions and rendered as unrecognizable ovals like `0/O`, and removed visually ambiguous pairs `Z/2` and `S/5`.

### Upgrade Notes

- Existing deployments are unaffected (only applies to fresh installs with an empty `users` table); existing users still on default credentials should change their password promptly.

## v2.3.6 (2026-11-27)

### Security

- Upgraded node tokens to timestamped HMAC-SHA256 with constant-time comparison and 1-hour expiration; static tokens are no longer accepted.
- Stripped user credentials (`Authorization`, `Cookie`, `token` query) when Master proxies requests to Workers, forwarding only node identity; panel-level endpoints (SSH credentials, LLM keys, settings, updates) require user auth and reject node tokens for writes on Master.
- Validated self-reported Worker addresses and node IDs on registration, enforcing the `worker` role; switched AI Agent remote node calls to node identity instead of self-signed user JWTs.
- Required in-panel confirmation for AI Agent stop, restart, remove, and prune actions (auto-denied after 5 minutes); non-interactive channels like WeChat reject them and direct users to the panel.
- Fixed Compose project name path traversal (returning HTTP 400); removed `sh -c` from `run/raw` in favor of direct tokenization and `docker` execution.
- Added XSS sanitization for frontend chat rendering; migrated auth tokens from `localStorage` to `SameSite=Lax` cookies.
- Applied login rate limiting by real client IP (`TRUSTED_PROXIES` behind reverse proxies) and added rate limiting to the CAPTCHA endpoint.
- Required old-password verification on password changes (including first-login forced changes), with a minimum length of 8 characters.

### New Features

- Added a bottom-right **Image Search** floating panel powered by `1ms.run` with persistent search results, `docker pull` copy, mirror/official registry switching, custom tags, and one-click pull to the active node.
- Added **Image Bookmarks** persisted with tags in the database for quick copy or pull.
- Added **Common Apps** with 15 built-in templates (MySQL, MariaDB, PostgreSQL, MongoDB, RabbitMQ, Nginx, Adminer, phpMyAdmin, Whoami, Gitea, Grafana, Uptime Kuma, Nextcloud, Vaultwarden, Jellyfin) pre-filling the create-container dialog with auto-generated passwords where needed.
- Added a **Run** button to each image row to pre-fill the create-container dialog.

### Deployment

- Automatically generated and persisted `JWT_SECRET` / `NODE_SECRET` to `./data/secrets.env` (`0600`) on first standalone/Master startup so sessions survive restarts without printing secrets to logs.
- Auto-loaded `KEY=VALUE` entries from `./data/secrets.env` on startup (real environment variables / `docker -e` take precedence).
- Updated `docker-compose.worker.yml` so secrets can live in the mounted `secrets.env` rather than shell arguments.
- Expanded README with binary startup, Worker setup examples, and environment variable documentation.

### Fixes

- Preserved startup commands, labels, UDP ports, and related settings during container recreation, with automatic rollback on failure.
- Fixed AI chat history fetching the oldest messages instead of the most recent; switched SSE payloads to standard JSON encoding.
- Aligned protected-path checks with actual deletion paths for container files; properly returned errors when `docker restart` fails.

### Upgrade Notes

- **Upgrade Master and all Workers simultaneously to v2.3.6** due to the new node token format.
- Worker `JWT_SECRET` and `NODE_SECRET` must match Master (check `./data/secrets.env` if auto-generated).
- Migrating login state from `localStorage` to cookies requires signing in again once after upgrading.
- Set `TRUSTED_PROXIES` (e.g., `127.0.0.1`) behind a reverse proxy for accurate client-IP rate limiting.
- Password changes now require the current password and at least 8 characters for the new password.

## v2.3.5 (2026-11-23)

### UI

- Migrated the entire frontend from Element Plus to `shadcn-vue` (Reka UI) + Tailwind CSS 4 with a dark-first visual redesign and a Docker-themed login animation.
- Added **Page Settings** for font size (default 16px), sidebar width, and accent theme color.
- Standardized dialog close buttons and enlarged container action icons.

### Multi-Node

- Added a **Node Topology** card to the dashboard showing node online status and container counts with an expanded modal and click-to-switch monitoring target.
- Extended node routing to image management so containers, images, networks, volumes, Compose, and registries all follow the active node and auto-refresh on switch.
- Added one-click **Web SSH** terminals from node lists and topology (AES-GCM encrypted credentials).
- Added a **Files** tab in the SSH dialog for remote browsing, inline editing, upload, download, delete, rename, and folder creation.
- Made SSH credential saving idempotent per `(node, host, port, username)` and fixed duplicate nodes created when Workers reconnect.

### AI Assistant

- Added provider presets (OpenAI, Anthropic, Gemini, Grok, DeepSeek, GLM) that auto-fill API URL, protocol format, and default model.

### Compose

- Fixed project name resolution so top-level `name:` in compose files takes precedence over directory names.
- Added live streaming Compose action output with auto-scroll (pausing on scroll-up and resuming at the bottom).
- Added an expanded Compose editor dialog with save, upload, and unsaved-changes confirmation.

### Performance

- Switched container stats to single-frame snapshots, cutting latency from ~1–2s to a few hundred milliseconds.
- Parallelized the two Docker calls behind image listing.
- Switched populated resource lists to silent background refresh on navigation.

### Fixes

- Fixed network container counts always showing `0` by cross-referencing containers.
- Fixed volumes page crashing when the backend returned `containers: null`.
- Fixed expired sessions staying on the current page instead of redirecting to login.
- Fixed Windows system metrics (CPU/memory/disk) always reporting `0` by adding platform-specific Windows API collectors (`GetSystemTimes`, `GlobalMemoryStatusEx`, `GetDiskFreeSpaceEx`).

### Deployment

- Made `JWT_SECRET` / `NODE_SECRET` optional in standalone/Master mode (randomly generated per startup when unset; still required and matched on Workers).
- Added update-check caching and mirror support (`RABBIT_UPDATE_MANIFEST_MIRROR_URL` defaulting to jsDelivr, plus `RABBIT_UPDATE_DOWNLOAD_PROXY`).
- Changed the default Docker example host mount directory to `/opt/rabbit-panel/`.

### Upgrade Notes

- Standalone/Master deployments start without explicit secrets (ephemeral random values); multi-node clusters still require matching secrets.
- Existing Docker deployments using a host path other than `/opt/rabbit-panel/` can keep their current mount path without migrating data.

## v2.3.4 (2026-11-07)

### Security

- Made `JWT_SECRET` and `NODE_SECRET` mandatory; startup and Compose reject missing, <32-character, or placeholder example secrets.
- Restricted inbound WeChat messages strictly to the QR-bound WeChat account; messages from other contacts are dropped without invoking the AI Agent.

### Notifications

- Added **Notification Binding** in the top-right user menu to save Showdoc push tokens, configure container scopes and rules, and send test notifications.
- Kept tokens server-side only (masked in UI); saving with an empty field preserves the existing token.

### Static Assets

- Enabled long-term caching and transfer compression for hashed frontend assets.

### Releases

- Added Windows `amd64` and `arm64` binaries to release artifacts.

### Upgrade Notes

- Deployments still using example secrets will refuse to start after upgrading; generate strong secrets with `openssl rand -hex 32`.

## v2.3.3 (2026-11-05)

### Protocol

- Switched default protocol back to HTTP; set `TLS_ENABLED=true` to enable HTTPS (still auto-generating self-signed certificates when none are provided).
- Preserved existing environment files on upgrade so machines with `TLS_ENABLED=true` continue using HTTPS.

### Windows

- Followed the active Docker CLI context when `DOCKER_HOST` is unset instead of connecting to the admin-only `docker_engine` pipe.

### Upgrade Notes

- Deployments without explicit `TLS_ENABLED=true` revert to HTTP after upgrading from v2.3.2; Docker Compose examples now default to HTTP.

## v2.3.2 (2026-10-22)

### Security: HTTPS Enabled by Default

The panel now starts with **HTTPS enabled by default**, generating a 10-year self-signed ECDSA P-256 certificate in `./data/certs/` on first launch when no certificate is supplied.

- Added `TLS_ENABLED` (default `true`), `TLS_CERT_FILE`, `TLS_KEY_FILE`, `TLS_SELF_SIGNED` (default `true`), and `TLS_HOSTS`.
- Added `HTTP_PORT` to listen on an extra HTTP port with 301 redirects to HTTPS while returning `OK` on `/api/health` for load balancers.
- Added `TLS_REDIRECT_PORT` when external and container ports differ (e.g., `-p 8443:3958`).
- Pinned ALPN to `http/1.1` so container terminal WebSocket upgrades continue working reliably.
- Automatically re-issued self-signed certificates when `TLS_HOSTS` changes, using a `<cert>.hosts` fingerprint marker so user-supplied certificates are never overwritten.
- Automatically marked login cookies `Secure` under HTTPS (including `X-Forwarded-Proto: https` behind reverse proxies) and switched container terminals to `wss://`.

### Multi-Node

- Added `NODE_TLS_INSECURE` and `NODE_CA_FILE` for inter-node HTTPS trust.
- Supported `https://` node addresses and inferred Worker `MASTER_URL` scheme from local TLS state when omitted.
- Fixed AI Agent cross-node calls hardcoding `http://` (which failed on HTTPS clusters).

### Upgrade Notes

- **HTTPS is enabled by default after upgrading**; set `TLS_ENABLED=false` if terminating TLS upstream or using plain HTTP.
- Browsers will warn on the initial self-signed certificate; use trusted certificates (`TLS_SELF_SIGNED=false` + `TLS_CERT_FILE` / `TLS_KEY_FILE`) in production.
- Multi-node clusters using self-signed certificates require `NODE_TLS_INSECURE=true` or a shared `NODE_CA_FILE`.
- Docker healthchecks support both HTTP and HTTPS automatically.

## v2.3.1 (2026-10-10)

### AI Assistant

- Supported Anthropic, OpenAI Chat Completions, and OpenAI Responses API formats.
- Added model-list loading once API URL, format, and API Key are filled.
- Added thinking toggle and reasoning effort levels (Low, Medium, High, Max).
- Added connection testing before saving configuration, and arranged AI Agent and WeChat settings side-by-side.
- Automatically listed containers when users ask about containers and the model skips tool calling.
- Added registered-node awareness for querying and managing containers, images, networks, volumes, and Compose (defaulting to the selected Worker or addressing a specific node via `node=<name or ID>`).

### WeChat

- Added WeChat iLink Bot QR code binding on the AI Agent settings page (Master only, masked token display, unbind/re-bind, text messages).

## v2.3.0 (2026-10-08)

### Multi-Node

- Workers register with Master on startup and send periodic heartbeats so online Workers appear in the node list.
- Added topbar and sidebar node switchers on Master so containers, networks, volumes, Compose, and registries follow the active node.
- Removed the web UI on Worker nodes, exposing only Master-facing APIs.
- Defaulted Master node name to `master` (overridable via `NODE_NAME`) and added `NODE_ADDRESS` for Workers.

### Compose

- Displayed newly created but unstarted Compose projects as `stopped`.

### Sign-In

- Enlarged login CAPTCHA images and centered characters.

### Registries

- Automatically used saved registry credentials when pulling images (including during container creation).
- Preserved existing passwords when editing registries with a blank password field, avoided orphan records on URL edits, and supported private-registry token auth in connection tests.
- Changed Docker config insecure registries to select from saved registries.

## v2.2.5 (2026-08-08)

- Added `RABBIT_UPDATE_CHECK_DISABLED=true` to disable update checks and skip `MANIFEST_URL` requests.

## v2.2.4 (2026-05-13)

### Update System

- Refactored binary updates into separate **Download** and **Apply** stages with real download progress, improved state recovery, failure cleanup, and detailed logs.
- Added the apply-update endpoint to back up, replace, and restart the service after download completes.
- Fixed systemd apply issues, custom install paths, stale task states, dirty files, and triggering updates when already on the latest version.

### AI Operations Assistant

- Restored core AI Agent tools for containers, images, networks, volumes, Compose, and system status.
- Fixed masked API key saves overwriting stored keys, empty history/clear bugs, session loading errors, and chat widget UX.

### Containers & Scheduling

- Fixed crashes and layout breaks from abnormal container stats fields.
- Fixed full/live container logs, terminal output, container inspect details, and stats pipelines.
- Improved container recreation, updates, file management, and local scheduling; added right-side creation logs with auto-scroll, minimize/restore, and cancellation.
- Fixed empty standalone node lists, missing best-node selection, and empty scheduled container responses.

### Compose / Registries / Volumes / Docker Config

- Unified API patterns and filled missing capabilities across registries, volumes, Compose, and Docker config.
- Fixed registry edit creating duplicates, stale lists after deletion, Compose selection/status/file/log issues, empty Docker config pages, and partial-failure resilience.

### Networks & Resource Usage

- Added connected container details to network inspection and improved usage/reference status across images, networks, and volumes.

## v2.2.0 (2026-05-11)

### Update System

- Added build metadata injection (`Version`, `Commit`, `BuildTime`) and update check, ignore-version, and update-now endpoints.
- Pointed update checks to `https://reisen7.github.io/rabbit-panel/latest.json`.
- Added binary self-update (per-arch download, SHA-256 verification, backup, and service restart) and Docker `latest` self-update (fixed tags notify without auto-updating).
- Added frontend update banners, dialogs, settings page, and header version badge.

### Release Automation

- Added the unified `release.yml` workflow to build frontend and Linux binaries on tag push, create/update GitHub Releases, generate `sha256sums.txt`, build/push Docker images, and publish `latest.json` to GitHub Pages.

### Resource Usage Detection

- Added In Use / Unused indicators and reference counts to image, network, and volume lists.

## v2.1.2 (2026-04-07)

- Changed default listen port from `9999` to `3958` to avoid port conflicts.

## v2.1.1 (2026-01-19)

- Expanded AI Agent tools with `run_container`, fixed image-pull waiting logic, and improved tool output formatting.

## v2.1.0 (2026-01-18)

- Added the AI Operations Assistant with natural-language interaction, multi-step execution, persisted chat history, SSE parsing, and floating chat UI.

## v2.0.2 (2026-01-15)

- Fixed container resource display issues.

## v2.0.1 (2026-01-13)

- Improved dashboard memory and disk display, added CPU/memory columns to container lists, and fixed network, log, and port display issues.

## v2.0.0 (2025-12-27)

- Added volume management, registry management, and Docker configuration management.

## v1.3.5 (2025-12-25)

- Fixed filesystem issues, improved container terminal display, and added command-mode container creation.

## v1.3.4 (2025-12-23)

- Added Docker CLI command parsing to launch containers and fixed container creation bugs.

## v1.3.3 (2025-12-22)

- Added memory usage monitoring.

## v1.3.2 (2025-12-20)

- Fixed image deletion issues.

## v1.3.1 (2025-12-20)

- Added network management, image building, Docker deployment support, and improved error handling and responsive layout.

## v1.3.0 (2025-12-18)

- Added i18n, container terminal, file management, and container configuration management; improved dark mode, container recreation, Docker API compatibility, and memory metrics.

## v1.2.0 (2025-12-17)

- Added dark mode, mobile responsiveness, pagination/search improvements, container creation, and a redesigned Compose UI.

## v1.1.0 (2025-12-16)

- Added single-binary deployment, user login authentication, node authentication, and improved multi-node management.

## v1.0.0 (2025-11-16)

- Initial release with container management, image management, system monitoring, and multi-architecture builds.
