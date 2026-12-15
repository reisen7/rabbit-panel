# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

Rabbit Panel is an AI-powered, lightweight Docker container management panel built with Go (backend) and Vue 3 (frontend). It supports multi-node management (Master/Worker architecture), runs as a single static binary with no external database, and targets resource-constrained devices (4GB+ RAM, ARM64/armv7/x86_64).

## Build & Run Commands

### Development

**Frontend (hot-reload dev server):**
```bash
cd frontend && npm install && npm run dev
# Runs on http://localhost:3000, proxies API/WS to the backend (http://localhost:3958 by default).
# Override with RABBIT_DEV_BACKEND=https://localhost:3958 when the backend runs with TLS_ENABLED=true
# (proxy sets secure:false so a self-signed cert still works).
```

**Backend (local):**
```bash
cd backend && go run main.go
# Listens on 0.0.0.0:3958 over HTTP by default
# JWT_SECRET and NODE_SECRET are optional in master/standalone mode: if unset, random values are generated on each start and printed to the log.
# If set, they must be at least 32 chars and not placeholder values. Worker mode requires both, matching the master.
# Use TLS_ENABLED=true go run main.go for HTTPS (self-signed cert auto-generated into ./data/certs)
```

### Production Build

```bash
./rabbit.sh build                  # Builds frontend + backend for current host architecture
./rabbit.sh build all              # Cross-compile all architectures (amd64, arm64, armv7)
./rabbit.sh build arm64            # Cross-compile for ARM64
./rabbit.sh build --skip-frontend  # Skip frontend build (use existing .dist/)
```

### Runtime Management

```bash
./rabbit.sh start    # Start the panel
./rabbit.sh stop     # Stop the panel
./rabbit.sh restart  # Restart
./rabbit.sh status   # Check running status
./rabbit.sh log      # Tail log file
```

### Frontend Tests

```bash
cd frontend && npm run test          # Run tests once
npm run test:watch                   # Watch mode
npm run test:coverage                # With coverage report
```

## Architecture

### Backend (Go, `/backend`)

Multi-package Go application using **Gin Web Framework**. Entry point is `main.go` which wires up the `App` struct (dependency injection container) and starts the Gin engine. Key packages:

| Package | Responsibility |
|---------|---------------|
| `config/` | App struct, env var loading, all service/repository injection |
| `router/` | All HTTP/WebSocket handlers (Gin), route registration |
| `service/` | Business logic layer (ContainerService, ImageService, etc.) |
| `repository/` | Data access layer — Docker API, SQLite, files |
| `middleware/` | JWT auth middleware, node auth middleware |
| `exec/` | Container terminal (WebSocket ↔ docker exec) |
| `agent/` | AI agent prompt templates |
| `tool/` | System stats utilities (CPU, memory, disk — Linux only) |
| `model/` | Data models |

**Architecture:**
- All services injected via `App` struct — no globals
- `IDockerRepository` interface wraps `*docker/client.Client` (testable)
- `ICacheRepository` for in-memory caches
- `ISQLiteRepository` for auth/sessions
- Frontend assets embedded via `//go:embed all:.dist` (the `all:` prefix is required — Go embed silently skips `_`-prefixed Vite chunks like `_plugin-vue_export-helper-*.js` otherwise)

**Data storage:** SQLite at `backend/data/auth.db` (modernc.org/sqlite, CGO-free) + JSON config at `backend/data/agent.json`. No external database required.

**Frontend assets** are embedded at compile time via `//go:embed all:.dist`. Missing paths under `assets/` return 404 (never `index.html`); other unknown paths fall back to `index.html` for SPA routing.

### Frontend (Vue 3 + TypeScript, `/frontend/src`)

- **Views** (`views/`): Page-level components — Dashboard, Containers, Images, Networks, Volumes, Registry, DockerConfig, Compose, Nodes, Login, AgentChat, AgentSettings
- **API clients** (`api/`): One file per backend resource (auth.ts, containers.ts, images.ts, etc.)
- **Pinia stores** (`stores/`): State management per feature domain
- **Locales** (`locales/`): i18n translations (Chinese/English)
- **Types** (`types/`): Shared TypeScript interfaces

The frontend is built by Vite into `backend/.dist/` and embedded into the Go binary.

### Multi-Node Architecture

- **Master**: Runs the full web UI + API, orchestrates workers
- **Worker**: Registers with master via `MASTER_URL`, receives container exec/scheduler commands, exposes only internal API endpoints
- **Communication**: Workers poll master heartbeat; master dispatches container operations to workers via HTTP; auth uses HMAC-SHA256 via shared `NODE_SECRET`

Environment variables `MODE` (master/worker), `JWT_SECRET`, `NODE_SECRET`, `MASTER_URL`, `PORT`, `HOST` control runtime behavior.

**Native HTTPS** (`config/tls.go`, `config/server.go`): HTTP is the **default** — `TLS_ENABLED` defaults to `false`. Set `TLS_ENABLED=true` to serve HTTPS. `TLS_SELF_SIGNED` defaults to `true`, so a first HTTPS run with no certs auto-generates a 10-year ECDSA self-signed cert (SANs from `TLS_HOSTS`, hostname, loopback and local interface IPs) under `./data/certs`. `TLS_CERT_FILE`/`TLS_KEY_FILE` point at an external cert. Self-signed certs are reissued when they expire **or when the host list changes** (tracked via a `<cert>.hosts` sidecar marker recording the cert's SHA-256 fingerprint plus the host list; a cert whose fingerprint no longer matches the marker — i.e. the user dropped in their own cert at the same path — is treated as user-provided and never overwritten). `HTTP_PORT` adds an optional HTTP→HTTPS redirect listener whose `/api/health` answers `OK` directly, and `TLS_REDIRECT_PORT` sets the public port used in the redirect target. The server is pinned to **HTTP/1.1** (`http.Server.Protocols` with only HTTP1) because `gorilla/websocket` cannot upgrade over HTTP/2 — do not re-enable h2 or the container terminal breaks (`config/tls_test.go` covers this). Node-to-node calls honour `NODE_TLS_INSECURE` / `NODE_CA_FILE`, and node addresses may carry an `https://` prefix (`service/node_tls.go`: `ParseNodeAddress`, `WithNodeScheme`, `nodeEndpoint`, `NewNodeHTTPClient`) — **every** cross-node HTTP call must go through `NewNodeHTTPClient`, never a bare `&http.Client{}`.

## Key Frameworks & Dependencies

**Backend:** Go 1.25, gin-gonic/gin v1.12, docker/docker v25, gorilla/websocket, golang-jwt/jwt/v5, modernc.org/sqlite

**Frontend:** Vue 3.5, Vite 7, shadcn-vue (Reka UI) + Tailwind CSS 4 + lucide-vue-next, Pinia 3, Vue Router 4, Vue i18n 11, ECharts + vue-echarts, Xterm.js 6, Axios, Marked, vue-sonner

## Important Notes

- Username is `admin`; the initial password is randomly generated on first boot (printed in the startup log, backed up to `data/secrets.env` until changed) or set via `ADMIN_PASSWORD` (password must be changed on first login)
- Default port: `3958`
- Docker socket must be mounted into the container/binary for container management
- Time sync between Master and Worker nodes must be within 1 hour (node auth uses JWT with 1-hour tolerance)
- The backend's WebSocket terminal handler lives in `router/container_terminal.go` — any changes to the exec/session protocol should be tested against the xterm.js frontend client
- Set `RABBIT_UPDATE_CHECK_DISABLED=true` to skip the update check (no outbound `MANIFEST_URL` fetch) — see `backend/service/update.go`
