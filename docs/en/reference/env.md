# Environment Variables Reference

Variables can be supplied via environment flags (`docker -e`, shell exports) or `./data/secrets.env` (`KEY=VALUE`, `#` comments supported). Priority: **Process Env > `secrets.env` > Defaults**.

## Core & Multi-Node

| Variable | Default | Description |
| --- | --- | --- |
| `MODE` | `master` | `master` (full UI & orchestration) or `worker` (node agent API only) |
| `HOST` / `PORT` | `0.0.0.0` / `3958` | Bind address and port |
| `DOCKER_HOST` | Auto | Docker daemon socket/endpoint |
| `ADMIN_PASSWORD` | Random | Optional custom initial `admin` password (min 8 chars) |
| `JWT_SECRET` | Auto on Master | Auth signing secret (min 32 chars). Required on Worker, matching Master |
| `NODE_SECRET` | Auto on Master | Node HMAC secret (min 32 chars). Required on Worker, matching Master |
| `MASTER_URL` | Empty | Master endpoint URL for Workers (`http://...` or `https://...`) |
| `NODE_NAME` | Hostname / `master` | Display name in UI |
| `NODE_ADDRESS` | Auto | Reachable `host:port` of the Worker (**required in Docker**) |
| `TRUSTED_PROXIES` | Empty | Comma-separated trusted proxy IPs/CIDRs for rate limiting |

## HTTPS / TLS

| Variable | Default | Description |
| --- | --- | --- |
| `TLS_ENABLED` | `false` | Enable native HTTPS |
| `TLS_SELF_SIGNED` | `true` | Auto-generate/reissue self-signed ECDSA certs |
| `TLS_CERT_FILE` | `./data/certs/server.crt` | PEM certificate file |
| `TLS_KEY_FILE` | `./data/certs/server.key` | PEM private key file |
| `TLS_HOSTS` | Empty | Extra comma-separated SAN domains/IPs for self-signed certs |
| `HTTP_PORT` | Empty | Optional HTTP port redirecting `301` to HTTPS (`/api/health` returns `OK`) |
| `TLS_REDIRECT_PORT` | Same as `PORT` | Public HTTPS port used in redirect URLs |
| `NODE_TLS_INSECURE` | `false` | Skip TLS verification for cross-node calls (self-signed clusters) |
| `NODE_CA_FILE` | Empty | Additional CA bundle trusted for cross-node HTTPS calls |

## Online Updates

| Variable | Default | Description |
| --- | --- | --- |
| `RABBIT_UPDATE_CHECK_DISABLED` | `false` | Disable outbound update manifest checks |
| `RABBIT_UPDATE_MANIFEST_MIRROR_URL` | jsDelivr | Manifest mirror URL (`off` to disable) |
| `RABBIT_UPDATE_DOWNLOAD_PROXY` | Empty | Optional GitHub download proxy prefix (SHA-256 still verified) |
| `RABBIT_UPDATE_DIR` | `./data/update` | Private `0700` staging directory for updates |
| `RABBIT_UPDATE_PUBLIC_KEY` | Empty | Optional Ed25519 public key to enforce signed update manifests |
