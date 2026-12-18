# Changelog

For the complete release history, see [CHANGELOG.md](https://github.com/reisen7/rabbit-panel/blob/main/.doc/CHANGELOG.md) and [GitHub Releases](https://github.com/reisen7/rabbit-panel/releases).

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
