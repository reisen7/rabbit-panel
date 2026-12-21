# Changelog

For the complete release history, see [CHANGELOG.md](https://github.com/reisen7/rabbit-panel/blob/main/.doc/CHANGELOG.md) and [GitHub Releases](https://github.com/reisen7/rabbit-panel/releases).

## v2.3.12 (2026-12-21)

### New features

- **All-nodes container overview & alert direct jump**: Added a Current Node / All Nodes switch on `/containers` backed by `GET /api/containers/all?with_meta=1`, with real-time node, status, image, and keyword filtering, explicit banners for offline, Docker-unhealthy, or query-failed nodes, and per-row target-node routing for all container actions, logs, terminal, config, files, and visible-page stats. Alert history records can now jump directly to locate the target container or open its logs while cleaning up one-shot query parameters.
- **Healthcheck-aware container recreation & stability window**: Recreating a running container now waits for the replacement's effective Docker `HEALTHCHECK` to report `healthy` (default 60s, configurable 1–120s) or observes a configurable stability window (default 3s, configurable 1–60s) when no healthcheck is defined. Early exit, restart, `unhealthy`, or timeout triggers immediate rollback; original/backup and replacement containers are protected from concurrent operations or schedules during recreation, inherited old-image healthchecks are cleared when switching images, and older Workers remain compatible.

### Fixes and improvements

- **Data safety & zero-downtime update guards**: Made container files over 1 MiB or binary/non-UTF-8 read-only to prevent silent truncation, and eliminated cross-file read/write races in the editor; serialized container prune (including AI Agent prune) against container recreation so rollback backups cannot be deleted; staged binary self-updates before stopping the service with automatic rollback/restart on any post-stop failure, plus active-task guards, cross-process locking, and stale-state recovery.
- **Backend reliability & multi-node scheduling**: Switched SFTP edit/upload to atomic same-directory temp writes with `Close()` error checks; unified `.yml`/`.yaml` resolution and atomic writes across Compose read/save/revision/exec and AI Agent tools; deferred WeChat sync cursor commits until batch completion with persisted message-ID deduplication; decoupled Master alert delivery into per-channel bounded async queues so slow webhooks never collide with Worker 8s timeouts; separated node heartbeat reachability from Docker health so unhealthy nodes are excluded from scheduling while keeping last valid metrics, and avoided querying local Docker twice in `/api/containers/all`.
- **Frontend UX, polling & layout polish**: Fixed lagged search inputs across five resource pages, surfaced HTTP 400 container creation validation errors, fixed mobile concurrent action feedback and minimized-task node targeting, fixed SSH credential bleed and cancelled-connect WebSockets, surfaced offline logout failures, plugged node and WeChat QR polling leaks, and scoped container stats to the visible page with node-switch cancellation. Also resolved 1280×800 table overflows, `/docker-config` floating button overlap, empty dropdown/loading placeholders, and stuck ignored-version banners after a prior failed update.

## v2.3.11 (2026-12-20)

### New features

- **Generic Webhook notifications**: Added a generic Webhook alert channel alongside Showdoc with custom HTTP methods, masked secret header storage/removal, JSON payload templates with presets (Generic / WeCom / DingTalk / Feishu), independent channel testing, per-channel push history, and dial-time SSRF protection blocking loopback, metadata, and private networks by default.
- **Node-scoped resource pruning**: Added previewed prune workflows for images, containers, and networks with cache-bypassed refresh, per-node busy/error isolation, clear upgrade guidance on older Workers, and `dead` container state labeling/filtering.
- **Automatic schedule follow on container recreation**: When a container is recreated through the panel, schedules and checks on the same node atomically migrate to the new container ID and wake the scheduler immediately (skipped on failure or rollback).
- **SSH known-hosts management**: Added a collapsible Known Hosts panel in the SSH dialog to inspect and reset pinned host fingerprints, using structured WebSocket close code `4409` and SFTP error code `SSH_HOST_KEY_MISMATCH` to prevent spoofed reset prompts.

### Fixes and improvements

- **Docker daemon config**: Fixed `iptables: false` and `cgroupfs` persistence, preserved unmanaged `daemon.json` keys and extra `exec-opts` on save, guarded Worker views with a Master-only notice and quick switch-back button, and ensured Insecure Registries always load from Master.
- **Networks, containers, and mobile navigation**: Fixed the empty `IPAM` column and English table overflow on `/networks`, restored container ID display in `Docker Run` logs, added the missing Page Settings entry to the mobile drawer, and fixed confirm-dialog stacking, `/schedules?notify=1` deep links, and duplicate error toasts.
- **System update UX**: Consolidated `UpdateDialog` into `MainLayout`, disabled no-op buttons when no update is available, made Restore Notice always reachable when a version is ignored, fixed minimize/restore across active stages, aligned Docker-mode actions, and surfaced real script failure lines.
- **Multi-node backend APIs & login rate limiting**: Fixed `POST /api/containers/schedule` Worker forwarding (`/api/containers/run`), label constraints, and port protocol parsing; implemented cross-node aggregation in `GET /api/containers/all`; raised login rate limit to 15/min with exact `Retry-After` feedback.
- **CI & release pipeline**: Added GitHub Actions CI checks, consolidated router SSE headers and typed JSON response helpers, and sped up multi-arch Docker release builds by packaging pre-compiled binaries with BuildKit GHA caching.

## v2.3.10 (2026-12-19)

### Fixes and improvements

- **CPU sampling**: Added a 1-second minimum sampling interval and a minimum CPU-time delta threshold to instantaneous CPU sampling, eliminating false 100% spikes caused by concurrent polling falling inside a single tick.
- **Windows system metrics**: Switched Windows CPU usage to instantaneous delta sampling to match Linux behavior, and rounded memory and disk usage percentages to one decimal place.
- **Release workflow**: Automatically backfills missing GitHub Release notes from `.doc/CHANGELOG.md` when a release body is blank or contains only the comparison link.

## v2.3.9 (2026-12-17)

### New features

- **Container settings**: Edit images, port mappings, mounts, and environment variables. Preview which changes apply live and which require recreating the container. If the replacement fails to start, the panel tries to restore the original container.
- **Scheduled tasks and batch checks**: Schedule container starts, stops, and restarts. Select multiple containers to create individual status checks and review their run history. Real-time alert rules still control failure and recovery notifications.
- **SSH file manager**: Copy, paste, or edit a path and press Enter to open it. A new button takes you to the parent directory.

### Fixes and improvements

- **SSH terminal**: Fixed a freeze that could occur when opening `vi` in the browser.
- **Multi-node monitoring**: The dashboard and resource lists now follow the selected node. Stale metrics are clearly marked.
- **Compose**: File version checks prevent overwriting concurrent edits. Failed saves preserve drafts, and tasks are shown separately for each node.
- **Images and volumes**: A gateway timeout during an image build or pull is reported as an unknown outcome. Preview unused volumes on the selected node and choose whether to include named volumes before pruning.
- **Sign-in**: Only a password is required by default. After three consecutive incorrect passwords from the same IP address, the next sign-in requires an image CAPTCHA.

### Before recreating a container

- Back up important files outside mounted directories. Scheduled tasks and checks use container IDs, so select the replacement container after recreation.

## v2.3.8 (2026-12-15)

- **Real-Time Container Alert Engine**: Live Docker event monitoring across Master and all Worker nodes, supporting non-zero exits, OOMKilled merging, health check failures, restart storms, recovery notifications, cooldowns, Showdoc push, and SQLite alert history.
- **Official Bilingual Docs & Landing Site**: Added VitePress documentation and showcase site (`docs/`) with automatic GitHub Pages publishing that coexists cleanly with `latest.json`.
- **Security Hardening**: Hardened online update chain (private `0700` staging, HTTPS/host allowlist, two-phase SHA-256, optional Ed25519 signatures), expanded AI confirmation guardrails, replay-protected v2 node auth, SSRF dial filtering, SSH TOFU host key pinning, and `0600` atomic secret persistence.
- **Reliability & Low-Memory Performance**: Full graceful shutdown, singleton cross-node `http.Transport`, SQLite WAL + single writer + `busy_timeout`, streaming `stdcopy` container logs (TTY & >64KB safe), fixed `.tar` directory downloads, `syscall.Statfs` & instantaneous CPU delta sampling, and single-query Compose listing.
- **UI Polish**: Responsive top header across `1024px`–`1920px+`, accurate AI assistant status badges, real memory/disk capacity display, and unified Vue i18n.
- **Upgrade Note**: Master and all Workers must be upgraded together to `v2.3.8` due to replay-protected v2 node tokens.

## v2.3.7 (2026-12-04)

- Replaced static default password with random 16-char initial password backed up to `data/secrets.env` (auto-removed after password change) plus `ADMIN_PASSWORD` support.
- Fixed missing glyphs and ambiguous characters in login captcha.

## v2.3.6 (2026-11-27)

- Added floating Image Search (1ms mirror & official registry), Favorites, and 15 one-click common app presets.
- Migrated auth to `HttpOnly` cookies, added AI confirmation cards, and auto-persisted secrets to `data/secrets.env`.
