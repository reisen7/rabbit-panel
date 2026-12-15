# Changelog

For the complete release history, see [CHANGELOG.md](https://github.com/reisen7/rabbit-panel/blob/main/.doc/CHANGELOG.md) and [GitHub Releases](https://github.com/reisen7/rabbit-panel/releases).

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
