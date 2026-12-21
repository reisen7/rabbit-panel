<div align="center">

# Rabbit Panel

**Ultra-lightweight AI-powered Docker management panel**

**English** | [简体中文](README.zh-CN.md)

[![GitHub Release](https://img.shields.io/github/v/release/reisen7/rabbit-panel)](https://github.com/reisen7/rabbit-panel/releases)
[![Docker Pulls](https://img.shields.io/docker/pulls/reisen7/rabbit-panel)](https://hub.docker.com/r/reisen7/rabbit-panel)
[![Go Version](https://img.shields.io/badge/Go-1.25-00ADD8)](backend/go.mod)
[![Platform](https://img.shields.io/badge/Platform-amd64%20%7C%20arm64%20%7C%20armv7-lightgrey)](#quick-start)
[![License](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

</div>

A single-binary Docker management panel with an embedded Vue 3 frontend and local SQLite storage, featuring multi-node cluster management, an AI operations assistant, real-time alerts, and in-panel self-updates. Listens on port `3958` over **HTTP** by default; set `TLS_ENABLED=true` to enable HTTPS.

## Contents

- [Features](#features)
- [Screenshots](#screenshots)
- [Quick Start](#quick-start)
  - [Docker (Recommended)](#docker-recommended)
  - [Docker Compose](#docker-compose)
  - [One-Line Script (systemd)](#one-line-script-systemd)
- [Multi-Node Deployment](#multi-node-deployment)
- [Binary Startup Examples](#binary-startup-examples)
- [Environment Variables](#environment-variables)
- [HTTPS](#https)
- [Build from Source](#build-from-source)
- [FAQ](#faq)
- [Changelog](#changelog)
- [License](#license)

## Features

- **Lightweight & Self-Contained**: Single binary with embedded frontend and local SQLite storage—no external database required.
- **Full Docker Stack Management**: Manage containers, images, networks, volumes, Compose projects, registry credentials, and Docker daemon settings, plus healthcheck-aware container recreation with automatic rollback.
- **Direct Container Operations**: Web terminal, live streaming logs, container file explorer, and inline file editor.
- **Monitoring & Real-Time Alerts**: System resource dashboard with real-time container anomaly alerts via Showdoc and generic Webhooks (WeCom / DingTalk / Feishu presets), alert push history, and one-click jump to container details and logs.
- **Multi-Node Cluster Management**: Master / Worker architecture to manage multiple hosts from one panel, including dashboard node topology, all-nodes container overview, per-node resource switching, and one-click Web SSH terminals and SFTP file management.
- **AI Operations Assistant**: Built-in provider presets (OpenAI, Anthropic, Gemini, Grok, DeepSeek, GLM), multi-protocol tool calling with in-panel confirmation guards, and optional WeChat QR binding for remote operations.
- **Security**: On-demand login CAPTCHA, forced first-login password change, SSH host key pinning (TOFU), and native HTTPS.
- **Experience**: Light / dark themes, English / Chinese UI, and one-click in-panel self-updates.

## Screenshots

| Dashboard | Containers | Images |
|:---:|:---:|:---:|
| <img src=".doc/images/image.png" width="340" alt="Dashboard (Node Topology)"> | <img src=".doc/images/image-1.png" width="340" alt="Container Management"> | <img src=".doc/images/image-2.png" width="340" alt="Image Management"> |

| Networks | Compose | Nodes |
|:---:|:---:|:---:|
| <img src=".doc/images/image-8.png" width="340" alt="Network Management"> | <img src=".doc/images/image-3.png" width="340" alt="Compose Management"> | <img src=".doc/images/image-4.png" width="340" alt="Node Management"> |

| Docker Config | AI Agent Settings | AI Assistant |
|:---:|:---:|:---:|
| <img src=".doc/images/image-7.png" width="340" alt="Docker Configuration"> | <img src=".doc/images/image-5.png" width="340" alt="AI Agent Settings"> | <img src=".doc/images/image-6.png" width="340" alt="AI Assistant Chat"> |

## Quick Start

> [!IMPORTANT]
> Sign in with your **password** only. After 3 consecutive failed attempts from the same IP address, an image CAPTCHA is required. On first startup, a random 16-character initial password is generated automatically:
>
> - Docker deployment: run `docker logs rabbit-panel` to find the initial password in the startup logs
> - Binary deployment: run `journalctl -u rabbit-panel | grep -A3 '初始.*密码（仅首次启动生成）'`
> - Or read the backup in the data directory: `cat /opt/rabbit-panel/data/secrets.env`
> - To set a custom initial password (at least 8 characters), pass `ADMIN_PASSWORD` via `-e ADMIN_PASSWORD=your-password` in `docker run`, or set it in `.env` / environment for Compose
>
> **A password change is required on first login.** Set a strong password immediately after deployment.

### Docker (Recommended)

```bash
docker run -d \
  --name rabbit-panel \
  --restart unless-stopped \
  -p 3958:3958 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /opt/rabbit-panel/compose_projects:/app/compose_projects \
  -v /opt/rabbit-panel/data:/app/data \
  -e TZ=Asia/Shanghai \
  reisen7/rabbit-panel:latest
```

### Docker Compose

```bash
git clone https://github.com/reisen7/rabbit-panel.git
cd rabbit-panel
docker compose -f docker-compose.deploy.yml up -d
```

### One-Line Script (systemd)

```bash
curl -fsSL https://raw.githubusercontent.com/reisen7/rabbit-panel/main/install.sh | bash
```

## Multi-Node Deployment

```bash
docker compose -f docker-compose.master.yml up -d   # Master
docker compose -f docker-compose.worker.yml up -d   # Worker
```

> [!IMPORTANT]
>
> - Worker `JWT_SECRET` and `NODE_SECRET` must match Master exactly, and clock skew between Master and Worker must stay under 1 hour.
> - Set Worker `MASTER_URL` to `http://master-ip:3958` (or `https://...` when Master has HTTPS enabled; if omitted, the scheme is inferred from Worker TLS state).
> - Set `NODE_ADDRESS` to `IP:port`; the Worker automatically prepends the protocol scheme.
> - When using self-signed certificates, set `NODE_TLS_INSECURE=true` or distribute your CA via `NODE_CA_FILE`; otherwise cross-node requests will fail TLS verification.

## Binary Startup Examples

All configuration is loaded via environment variables (see [Environment Variables](#environment-variables)).

> [!IMPORTANT]
> **Single config file convention: `./data/secrets.env`** (one `KEY=VALUE` per line, `#` comments supported). The binary **reads this file automatically on startup**—no `source` or systemd `EnvironmentFile` needed. Precedence: explicit environment variables (`docker -e`, shell `export`) > `secrets.env`. Auto-generated secrets are appended to this same file without overwriting your entries. Paths are relative to the working directory, so always start the binary from the same directory.

**Direct Run (Linux / macOS)**

```bash
# Minimal startup: no configuration needed
./rabbit-panel-linux-amd64
```

On first launch, `JWT_SECRET` and `NODE_SECRET` are automatically generated and saved to `./data/secrets.env` (`0600`, owner-readable only) so secrets persist across restarts:

```bash
cat ./data/secrets.env    # Copy these values when configuring Workers
```

To customize settings, append them to the same file and restart:

```bash
mkdir -p data
cat >> data/secrets.env <<'EOF'
TLS_ENABLED=true
PORT=3958
EOF
./rabbit-panel-linux-amd64
```

**One-Line Script (systemd)**

Write settings into `./data/secrets.env` and run `systemctl restart rabbit-panel`—the binary loads the file directly without editing the unit's `EnvironmentFile`.

**Windows**

Same as Linux: place `data\secrets.env` next to the `.exe` and launch the binary directly.

**Worker Node Example**

Write the Worker configuration into its data directory and start the binary:

```bash
mkdir -p data
cat > data/secrets.env <<'EOF'
MODE=worker
MASTER_URL=http://x.x.x.x:3958
JWT_SECRET=exact-same-value-as-master
NODE_SECRET=exact-same-value-as-master
NODE_NAME=worker-1
PORT=10001
EOF

./rabbit-panel-linux-amd64
```

Copy the secrets from Master with `cat ./data/secrets.env`. Make sure **every character matches**—even a single missing character causes authentication failure.

- `MASTER_URL` is the Master panel URL; `NODE_ADDRESS` is this Worker's reachable `IP:port` from Master (optional for bare-metal binary installs via outbound IP auto-detection; **required for Docker deployments** so Master does not get a container IP).
- `JWT_SECRET` and `NODE_SECRET` must match Master and be at least 32 characters; Workers refuse to start without them.
- Add `NODE_TLS_INSECURE=true` if Master uses a self-signed HTTPS certificate.
- In Docker deployments, pass variables via `-e` or write them to the mounted `data/secrets.env` (`-e` takes precedence).

## Environment Variables

| Variable | Description |
| --- | --- |
| `MODE` | `master` (default) or `worker` |
| `HOST` / `PORT` | Listen address and port; defaults to `0.0.0.0` / `3958` |
| `DOCKER_HOST` | Docker daemon address; follows the active Docker CLI context (local socket) when unset |
| `JWT_SECRET` | Login token signing secret. Optional on Master/standalone (auto-generated and saved to `./data/secrets.env` with `0600` on first launch so sessions survive restarts). Must be ≥32 chars and not an example value (`openssl rand -hex 32`). Required on Workers. |
| `NODE_SECRET` | Inter-node authentication secret; same rules as `JWT_SECRET`. Required on Workers and must match Master. |
| `MASTER_URL` | Master panel URL that Workers connect to, e.g., `http://x.x.x.x:3958` (or `https://...` when HTTPS is enabled on Master) |
| `NODE_NAME` / `NODE_ADDRESS` | Worker display name (e.g., `worker-1`) and Master-reachable address (`x.x.x.x:10001`). Auto-detected if omitted on bare metal; **must be explicitly set in Docker deployments**. |
| `RABBIT_UPDATE_CHECK_DISABLED` | Set to `true` to disable update checks and hide update prompts in the UI |
| `RABBIT_UPDATE_MANIFEST_MIRROR_URL` | Mirror URL for the update manifest (defaults to jsDelivr; set to `off` to disable). Note jsDelivr may cache branch files for up to ~12 hours. |
| `RABBIT_UPDATE_DOWNLOAD_PROXY` | Optional download proxy prefix for `github.com` release assets (e.g., `https://ghfast.top/`). Binaries are always SHA-256 verified, and manifests missing checksums are rejected. |

## HTTPS

Rabbit Panel starts with HTTP by default. Set `TLS_ENABLED=true` to enable HTTPS. When no certificate is provided (`TLS_SELF_SIGNED` defaults to `true`), a 10-year self-signed certificate is automatically created in `./data/certs/` on first launch (browser warnings are expected for self-signed certs).

| Variable | Default | Description |
| --- | --- | --- |
| `TLS_ENABLED` | `false` | Set to `true` to enable HTTPS |
| `TLS_CERT_FILE` | `./data/certs/server.crt` | Path to PEM certificate (may include chain) |
| `TLS_KEY_FILE` | `./data/certs/server.key` | Path to PEM private key |
| `TLS_SELF_SIGNED` | `true` | Auto-generate self-signed cert when missing, expired, or `TLS_HOSTS` changes |
| `TLS_HOSTS` | empty | Comma-separated extra domains/IPs for the self-signed cert (`localhost`, `127.0.0.1`, `::1`, hostname, and local interface IPs are included by default) |
| `HTTP_PORT` | empty | Optional extra HTTP port issuing 301 redirects to HTTPS (`/api/health` returns `OK` directly) |
| `TLS_REDIRECT_PORT` | same as `PORT` | External HTTPS port used in redirect targets (required for port mappings like `-p 8443:3958`) |
| `NODE_TLS_INSECURE` | `false` | Skip TLS certificate verification for inter-node calls (self-signed setups) |
| `NODE_CA_FILE` | empty | Extra trusted CA certificate path for inter-node calls |

**Self-Signed Certificate**: Persisted in the data volume across restarts and automatically re-issued whenever `TLS_HOSTS` changes.

```bash
-e TLS_ENABLED=true \
-e TLS_HOSTS=panel.example.com,x.x.x.x \
-e HTTP_PORT=3959
```

**External Certificate**: Disable self-signing, mount the certificate directory, and point to the files.

```bash
-v /etc/letsencrypt:/etc/letsencrypt:ro \
-e TLS_ENABLED=true \
-e TLS_SELF_SIGNED=false \
-e TLS_CERT_FILE=/etc/letsencrypt/live/panel.example.com/fullchain.pem \
-e TLS_KEY_FILE=/etc/letsencrypt/live/panel.example.com/privkey.pem
```

- Mount the entire `/etc/letsencrypt` directory: files under `live/` are symlinks into `archive/`, so mounting only `live/xxx` breaks them. Do not place external certs inside `/app/data/certs` (reserved for self-signed certs).
- Certificates are loaded on startup; restart after renewal: `certbot renew --deploy-hook "docker restart rabbit-panel"`.
- If Nginx or Cloudflare already terminates TLS in front of Rabbit Panel, keep default HTTP; login cookies still receive the `Secure` flag when `X-Forwarded-Proto: https` is forwarded.
- The server stays on HTTP/1.1 because container terminals rely on WebSocket upgrades; the frontend automatically uses `wss://` on HTTPS pages.
- Self-signed certificates encrypt traffic in transit but do not prevent MITM attacks; use trusted certificates in production. A companion `server.crt.hosts` fingerprint marker ensures manually replaced certificates are never overwritten. Delete `./data/certs/` and restart to regenerate a self-signed certificate.

## Build from Source

Requirements: Go 1.25+, Node.js ≥ 20.19 (Vite 7), npm or pnpm.

```bash
git clone https://github.com/reisen7/rabbit-panel.git
cd rabbit-panel

./rabbit.sh build                  # Frontend + backend for current host arch (use rabbit.bat on Windows)
./rabbit.sh build all              # Cross-compile all supported platforms
./rabbit.sh build --skip-frontend  # Skip frontend build and reuse existing backend/.dist
```

Frontend assets are built into `backend/.dist/` and embedded via `go:embed` into a single executable.

Local development:

```bash
# Backend: listens on 0.0.0.0:3958 (HTTP) by default; set TLS_ENABLED=true for self-signed HTTPS
cd backend && go run main.go

# Frontend: runs on :3000 and proxies API / WebSocket to :3958
# If backend uses HTTPS: RABBIT_DEV_BACKEND=https://localhost:3958 npm run dev
cd frontend && npm install && npm run dev
```

Tests:

```bash
cd frontend && npm run test     # Frontend tests (Vitest)
cd backend && go test ./...     # Backend tests
```

Tech stack: Go 1.25 + Gin + modernc/sqlite + Docker API | Vue 3 + TypeScript + Vite + Tailwind CSS 4 + shadcn-vue (Reka UI) + Pinia + ECharts + xterm.js.

## FAQ

**Forgot your password?**
If you have not changed the initial password yet, check `INITIAL_ADMIN_PASSWORD` in `./data/secrets.env`. If you already changed it and forgot it, stop the panel, delete `auth.db` from the data directory (inside the mounted `data` volume for Docker), and restart—a new random initial password will be generated and printed to the startup logs. This resets all users and login sessions.

**`docker.sock` permission error on binary deployment?**
Ensure the service user has access to `/var/run/docker.sock` (e.g., add the user to the `docker` group) or set `DOCKER_HOST` to an accessible Docker daemon.

**Update notification never appears?**
Check whether `RABBIT_UPDATE_CHECK_DISABLED` is set to `true`. By default, the update manifest is served through jsDelivr, which may cache branch content for up to ~12 hours.

## Changelog

See [.doc/CHANGELOG.md](.doc/CHANGELOG.md) and [GitHub Releases](https://github.com/reisen7/rabbit-panel/releases).

## License

[MIT License](LICENSE)
