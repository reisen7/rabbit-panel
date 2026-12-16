# Quick Start

Rabbit Panel listens on port `3958` over HTTP by default (set `TLS_ENABLED=true` for native HTTPS) and requires no external database.

::: tip First sign-in
Enter your **password** to sign in. After three consecutive incorrect passwords from the same IP address, enter the image code when prompted. By default, Rabbit Panel generates a random 16-character password on first startup. You can find it here:
- **Docker**: `docker logs rabbit-panel`
- **systemd**: `journalctl -u rabbit-panel | grep -A3 '初始.*密码（仅首次启动生成）'`
- **Data directory backup**: `cat /opt/rabbit-panel/data/secrets.env` (`INITIAL_ADMIN_PASSWORD`)

Set `ADMIN_PASSWORD` (min 8 chars) to specify your own initial password. Changing the password is required on first login, after which the backup entry is automatically removed.
:::

## Docker (Recommended)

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

Open `http://<server-ip>:3958` in your browser.

## Docker Compose

```bash
git clone https://github.com/reisen7/rabbit-panel.git
cd rabbit-panel
docker compose -f docker-compose.deploy.yml up -d
```

## One-Line Script (Linux systemd)

```bash
curl -fsSL https://raw.githubusercontent.com/reisen7/rabbit-panel/main/install.sh | bash
```

Write custom settings into `./data/secrets.env` and restart with `systemctl restart rabbit-panel`.

## Standalone Binary

Download the binary for your platform (`amd64` / `arm64` / `armv7` / `windows`) from [GitHub Releases](https://github.com/reisen7/rabbit-panel/releases):

```bash
chmod +x rabbit-panel-linux-amd64
./rabbit-panel-linux-amd64
```

`JWT_SECRET` and `NODE_SECRET` are auto-generated on first boot and persisted in `./data/secrets.env` (`0600`) so sessions survive restarts.

## Build from Source

Requirements: Go `1.25+`, Node.js `>= 20.19`.

```bash
git clone https://github.com/reisen7/rabbit-panel.git
cd rabbit-panel

./rabbit.sh build                  # Frontend + backend for current arch
./rabbit.sh build all              # Cross-compile amd64 / arm64 / armv7
./rabbit.sh build --skip-frontend  # Reuse existing backend/.dist
```
