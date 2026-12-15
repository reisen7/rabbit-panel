# FAQ

### Forgot the admin password?

- **Haven't changed the initial password yet**: Check `INITIAL_ADMIN_PASSWORD` in `./data/secrets.env`.
- **Already changed and forgotten**: Stop Rabbit Panel, remove `auth.db` (plus `auth.db-wal` / `auth.db-shm`) in the data directory, and restart. A new random password will be generated and logged.

### Permission denied on `/var/run/docker.sock`?

Add the service user to the `docker` group (`usermod -aG docker <user>`) or point `DOCKER_HOST` to an accessible Docker daemon.

### Worker shows offline in Docker deployment?

Always set `-e NODE_ADDRESS=<worker-host-ip>:<port>` so Master does not try to connect to an unreachable container bridge IP, and verify `JWT_SECRET` and `NODE_SECRET` match Master exactly.

### Container terminal or SSH terminal fails to connect?

Ensure your reverse proxy forwards WebSocket headers (`Upgrade` and `Connection: upgrade`) and uses HTTP/1.1 upstream (`gorilla/websocket` requires HTTP/1.1).

### SSH reports host key mismatch?

Rabbit Panel enforces TOFU host key pinning. If the target server was legitimately reinstalled, remove the old known-host entry and reconnect.
