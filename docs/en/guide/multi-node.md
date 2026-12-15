# Multi-Node Cluster

Rabbit Panel uses a lightweight **Master / Worker** architecture so you can operate multiple Docker hosts from a single web UI—including containers, images, networks, volumes, Compose stacks, Web SSH / SFTP, and centralized anomaly alerts.

## Architecture Highlights

- **Single Control Plane**: Only Master serves the web UI and user login; Workers expose authenticated internal APIs only.
- **Replay-Protected v2 Node Auth**: Cross-node calls use request-bound HMAC-SHA256 tokens with single-use nonces. Master strips user cookies/JWTs before proxying to Workers.
- **Self-Healing Heartbeats**: Workers report once every 10 seconds and automatically re-register if Master restarts and returns `404` on heartbeat.
- **Built-in Web SSH & SFTP**: Launch SSH terminals and SFTP browsers directly from the Nodes list or Dashboard topology, with AES-GCM encrypted credentials and SQLite TOFU host key pinning.

## 1. Start Master

Deploy Master normally or with:

```bash
docker compose -f docker-compose.master.yml up -d
```

Retrieve the generated cluster secrets from Master:

```bash
cat /opt/rabbit-panel/data/secrets.env
```

## 2. Start Worker Nodes

Create `data/secrets.env` on each Worker host:

```ini
MODE=worker
MASTER_URL=http://<Master-IP>:3958
JWT_SECRET=<same JWT_SECRET as Master>
NODE_SECRET=<same NODE_SECRET as Master>
NODE_NAME=worker-1
PORT=10001
```

Then start the binary (or run `docker compose -f docker-compose.worker.yml up -d`).

::: warning Important for Docker Workers
When running a Worker inside Docker, **always set `NODE_ADDRESS=<host-ip>:<port>`** so Master receives a reachable host address instead of an internal bridge IP.
:::

## Notes

1. `JWT_SECRET` and `NODE_SECRET` must match Master exactly (at least 32 characters).
2. Keep system clocks synced across nodes (NTP recommended).
3. When Master uses self-signed HTTPS, set `MASTER_URL=https://...` and `NODE_TLS_INSECURE=true` (or provide `NODE_CA_FILE`).
