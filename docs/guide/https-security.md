# HTTPS 与安全架构

## 原生 HTTPS

Rabbit Panel 默认以 HTTP 监听 `3958`。只需设置 `TLS_ENABLED=true` 即可启用原生 HTTPS：

- **自动自签证书（默认 `TLS_SELF_SIGNED=true`）**：首次开启 HTTPS 且未提供外部证书时，会在 `./data/certs/` 自动签发一张 10 年有效的 ECDSA 自签证书，SAN 自动包含 `localhost`、`127.0.0.1`、`::1`、主机名、本机网卡 IP 以及 `TLS_HOSTS` 指定的额外域名/IP。
- **自签证书保护**：证书旁记录了指纹与域名列表；若你在同路径放了自己的证书，面板识别指纹不一致后不会覆盖。修改 `TLS_HOSTS` 则自动重签。

### 自签 HTTPS + HTTP 自动跳转示例

```bash
docker run -d \
  --name rabbit-panel \
  -p 3958:3958 \
  -p 3959:3959 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /opt/rabbit-panel/data:/app/data \
  -e TLS_ENABLED=true \
  -e TLS_HOSTS=panel.example.com,192.168.1.10 \
  -e HTTP_PORT=3959 \
  reisen7/rabbit-panel:latest
```

### 使用已有证书（如 Let's Encrypt）

```bash
-v /etc/letsencrypt:/etc/letsencrypt:ro \
-e TLS_ENABLED=true \
-e TLS_SELF_SIGNED=false \
-e TLS_CERT_FILE=/etc/letsencrypt/live/panel.example.com/fullchain.pem \
-e TLS_KEY_FILE=/etc/letsencrypt/live/panel.example.com/privkey.pem
```

::: warning Let's Encrypt 挂载提示
请挂载整个 `/etc/letsencrypt` 目录（不要只挂 `live/xxx`），因为 `live/` 内是符号链接，单独挂载会导致断链报错。证书续期后需重启容器生效。
:::

### 反向代理（Nginx / Caddy / Cloudflare）

若前方已有反代完成 TLS 终止，面板保持默认 HTTP 启动即可：
- 请务必设置 `TRUSTED_PROXIES`（例如 `127.0.0.1`），以便按真实客户端 IP 限流；
- 反代转发 `X-Forwarded-Proto: https` 时，登录 Cookie 会自动附带 `Secure` 属性；
- 容器终端与 SSH 终端依赖 WebSocket，请确保反代配置了 `Upgrade` / `Connection` 转发。

## 内置安全机制一览

- **账号与会话**：全新部署随机生成 16 位初始密码并强制首次改密；登录态存放于 `HttpOnly` + `SameSite=Lax` Cookie（不在 `localStorage` 存 Token）。
- **登录保护**：同一 IP 连续输错 3 次密码后，下一次登录还需填写图片验证码。登录成功或距上次密码错误满 15 分钟后，失败计数清零。每个 IP 每分钟最多提交 5 次登录请求、获取 30 次验证码。超过限制后，请等到下个计数窗口再试。
- **多节点隔离与防 SSRF**：节点通信采用请求绑定 + 单次 Nonce 的 HMAC-SHA256 认证；Master 读/写端点在非 Worker 模式下不接受节点 Token；节点地址与拨号阶段均拦截内网元数据地址（如 `169.254.169.254`）与环回地址。
- **SSH 主机指纹校验（TOFU）**：内置 SSH/SFTP 连接首次自动固定目标主机公钥指纹至 SQLite，后续变更自动拦截防中间人攻击，并支持在面板管理/重置已知主机指纹。
- **敏感文件最小权限**：`secrets.env`、`auth.db`、`agent.json`、`registries.json`、`notify.json`、`wechat.json` 均以 `0600` 原子落盘（临时文件 + `fsync` + 重命名）。Compose 项目的 `.env` 同样固定为 `0600` 并以 ETag 乐观锁防止并发覆盖。
- **操作审计与脱敏**：SQLite 操作审计日志滚动保留最近 1,000 条，仅记录路由元数据（操作人、来源、节点、资源、目标、动作、状态），不保存请求体与密码 / Token 等密钥，并覆盖代理到 Worker 的变更操作；容器配置导出默认脱敏敏感值，一键只读 AI 诊断在客户端与服务端双重脱敏敏感信息。
- **安全在线更新**：更新产物落在私有 `0700` 目录，下载与应用两阶段二次校验 SHA-256，强制 HTTPS 与 GitHub 白名单域名，并支持 Ed25519 清单签名校验。
