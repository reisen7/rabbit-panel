# 常见问题

### 忘记管理员密码怎么办？

- **还没改过初始密码**：直接查看数据目录下的 `data/secrets.env` 中的 `INITIAL_ADMIN_PASSWORD` 行。
- **已经改过密码但忘记了**：停止面板，删除数据目录下的 `auth.db`（以及同目录的 `auth.db-wal`、`auth.db-shm`），重启后会自动生成新的随机初始密码并输出到启动日志（注意：这会重置本地用户与会话表）。

### 二进制启动报 `docker.sock` 权限不足？

确保运行进程的用户拥有访问 `/var/run/docker.sock` 的权限（例如 `usermod -aG docker <user>` 后重新登录），或通过 `DOCKER_HOST` 指定可访问的 Docker 守护进程。

### Docker 部署 Worker 后节点在 Master 上显示离线或无法代理操作？

Docker 容器内默认无法自动探测宿主机公网/局域网 IP。请给 Worker 容器显式添加：

```bash
-e NODE_ADDRESS=<Worker宿主机IP>:<宿主机映射端口>
```

同时确认 Master 能直接访问该 `IP:端口`，且两端 `JWT_SECRET`、`NODE_SECRET` 完全一致。

### 容器终端或 SSH 终端连接失败？

- 若经过 Nginx / Caddy 等反向代理，请确认启用了 WebSocket 转发头（`Upgrade` 与 `Connection: upgrade`）。
- 面板内置服务默认固定在 HTTP/1.1（`gorilla/websocket` 升级需要），如果反代强制后端走 HTTP/2，请将其改回 HTTP/1.1。

### SSH 连接提示「主机公钥指纹已变更」？

面板默认启用 TOFU（首次信任）主机密钥固定以防止中间人攻击。如果目标服务器确实重装了系统或重建了 SSH 密钥，删除对应的已知主机指纹后重新连接即可重新固定。

### 为什么更新提示没有立刻出现？

请先确认未设置 `RABBIT_UPDATE_CHECK_DISABLED=true`。默认清单镜像源经过 jsDelivr 缓存，新版本发布后可能存在一定缓存延迟，可在更新弹窗内手动触发检查。
