# 多节点集群部署

Rabbit Panel 采用轻量 **Master / Worker** 架构：只需在 Master 打开 Web 面板，即可在一个界面中统一管理所有主机的容器、镜像、网络、存储卷、Compose 项目，并支持一键打开节点 Web SSH / SFTP 与统一接收全集群容器异常告警。

## 架构特点

- **单入口管理**：仅 Master 提供 Web UI 与管理员登录，Worker 不创建本地用户、仅对外提供受保护的节点内部接口。
- **防重放 v2 节点认证**：Master 与 Worker 间通信使用请求绑定 + 单次 Nonce 的 HMAC-SHA256 签名；Master 代理请求时剥离管理员 Cookie/JWT，防止恶意 Worker 反向越权。
- **自动重连与低开销心跳**：Worker 每 10 秒上报一次节点状态；若 Master 重启导致节点表清空，Worker 收到心跳 `404` 会立刻自动重新注册。
- **内置 Web SSH 与 SFTP**：节点列表和仪表盘拓扑可直接打开 SSH 终端与 SFTP 文件管理器，密码经 AES-GCM 加密存储，主机公钥采用 TOFU 指纹校验防中间人劫持。

## 1. 启动 Master 节点

Master 节点按[快速开始](/guide/getting-started)正常启动即可，或使用仓库自带编排：

```bash
docker compose -f docker-compose.master.yml up -d
```

启动后在 Master 数据目录查看自动生成的集群密钥：

```bash
cat /opt/rabbit-panel/data/secrets.env
```

记下其中的 `JWT_SECRET` 和 `NODE_SECRET`。

## 2. 启动 Worker 节点

### 方式 A：二进制部署 Worker

在 Worker 主机的数据目录写入 `data/secrets.env`：

```ini
MODE=worker
MASTER_URL=http://<Master-IP>:3958
JWT_SECRET=<与 Master 完全一致的 JWT_SECRET>
NODE_SECRET=<与 Master 完全一致的 NODE_SECRET>
NODE_NAME=worker-1
PORT=10001
```

直接启动即可：

```bash
./rabbit-panel-linux-amd64
```

### 方式 B：Docker / Compose 部署 Worker

```bash
docker compose -f docker-compose.worker.yml up -d
```

::: warning Docker 部署 Worker 必看
在容器内运行 Worker 时，**必须显式设置 `NODE_ADDRESS=<宿主机IP>:<映射端口>`**，否则自动探测会拿到 Docker 内网 IP，导致 Master 无法回连该 Worker。
:::

## 注意事项

1. **密钥一致**：Worker 的 `JWT_SECRET`、`NODE_SECRET` 必须与 Master 完全一致（至少 32 字符），漏一个字符都会认证失败。
2. **时间同步**：Master 与 Worker 系统时间差需控制在合理范围内（建议开启 NTP）。
3. **HTTPS 集群**：Master 开启 HTTPS 时，`MASTER_URL` 写 `https://...`；若使用自签证书，在节点环境变量中添加 `NODE_TLS_INSECURE=true` 或配置 `NODE_CA_FILE` 信任私有 CA。
4. **同版本升级**：跨大版本升级节点认证协议时，请同步升级 Master 与全部 Worker。
