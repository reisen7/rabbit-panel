# HTTPS & Security Architecture

## Native HTTPS

Rabbit Panel defaults to HTTP on port `3958`. Set `TLS_ENABLED=true` to serve native HTTPS:

- **Automatic Self-Signed ECDSA Cert (`TLS_SELF_SIGNED=true`)**: Generates a 10-year cert under `./data/certs/` covering `localhost`, loopback IPs, hostname, local interface IPs, and any extra entries in `TLS_HOSTS`. Reissues automatically if expired or when `TLS_HOSTS` changes, while never overwriting user-supplied certs.
- **HTTP→HTTPS Redirect**: Set `HTTP_PORT` (and `TLS_REDIRECT_PORT` if external port mapping differs) to redirect HTTP traffic with `301` while serving `/api/health` directly.

### External Certificates (Let's Encrypt)

```bash
-v /etc/letsencrypt:/etc/letsencrypt:ro \
-e TLS_ENABLED=true \
-e TLS_SELF_SIGNED=false \
-e TLS_CERT_FILE=/etc/letsencrypt/live/panel.example.com/fullchain.pem \
-e TLS_KEY_FILE=/etc/letsencrypt/live/panel.example.com/privkey.pem
```

Mount the full `/etc/letsencrypt` directory so symlinks inside `live/` resolve properly.

### Behind Reverse Proxy

Keep HTTP enabled on the panel and set `TRUSTED_PROXIES` (e.g. `127.0.0.1`) so IP rate limiting reads real client IPs. Ensure WebSocket upgrade headers are forwarded for container and SSH terminals.

## Security Highlights

- **Authentication**: Random 16-character initial password, forced first-login password change, and `HttpOnly` + `SameSite=Lax` cookies.
- **Login protection**: After three consecutive incorrect passwords from one IP address, the next sign-in also requires an image code. A successful sign-in or 15 minutes without another incorrect password resets the count. Each IP can submit up to 5 login requests and fetch up to 30 images per one-minute window. If you reach a limit, wait for the next window.
- **Multi-Node Isolation & SSRF Defense**: Request-bound v2 HMAC tokens with single-use nonces, user-only read/write isolation on Master, and dial-time blocking of link-local/cloud metadata (`169.254.169.254`) and loopback targets.
- **SSH Host Key Pinning (TOFU)**: Persists target host public keys in SQLite and blocks changed keys to prevent MITM attacks.
- **Strict File Permissions**: Secrets and config files (`secrets.env`, `auth.db`, `agent.json`, `registries.json`, `notify.json`, `wechat.json`) are atomically written with `fsync` and `0600` permissions. Compose `.env` files are also always `0600` and guarded by ETag optimistic locking against concurrent overwrites.
- **Audit & Redaction**: The SQLite operation audit log keeps a rolling 1,000 rows of route metadata only (actor, source, node, resource, target, action, status), never request bodies or secrets such as passwords and tokens, and covers mutations proxied to Workers. Container export masks sensitive values by default, and one-click read-only AI diagnosis redacts secrets on both client and server.
- **Hardened Online Updates**: Private `0700` update staging directory, HTTPS + GitHub host allowlist, two-phase SHA-256 verification, and optional Ed25519 manifest signature verification.
