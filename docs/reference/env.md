# 环境变量参考

所有配置均可通过环境变量或数据目录下的 `./data/secrets.env` 文件提供（每行一个 `KEY=VALUE`，支持 `#` 注释）。优先级：**进程环境变量（如 `docker -e`） > `secrets.env` > 默认值**。

## 基础与集群配置

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MODE` | `master` | 运行模式：`master`（完整面板 + 调度）或 `worker`（仅节点接口） |
| `HOST` | `0.0.0.0` | 监听地址 |
| `PORT` | `3958` | 服务端口 |
| `DOCKER_HOST` | 自动探测 | Docker 守护进程地址，默认沿用 Docker CLI 当前 context / 本机 socket |
| `ADMIN_PASSWORD` | 随机生成 | 首次初始化 `admin` 账户时指定的初始密码（至少 8 位） |
| `JWT_SECRET` | Master 自动生成 | 登录令牌密钥（至少 32 字符）。Master 自动持久化到 `data/secrets.env`；Worker 必填且与 Master 一致 |
| `NODE_SECRET` | Master 自动生成 | 节点 HMAC 认证密钥（至少 32 字符）。规则同 `JWT_SECRET`，Worker 必填且与 Master 一致 |
| `MASTER_URL` | 空 | Worker 连接的 Master 地址，如 `http://192.168.1.10:3958` 或 `https://...` |
| `NODE_NAME` | 主机名 / `master` | 节点在界面上的展示名称（如 `master-1`、`worker-1`） |
| `NODE_ADDRESS` | 自动探测 | Master 访问该 Worker 的地址（`宿主机IP:端口`）。**Docker 部署 Worker 必填** |
| `TRUSTED_PROXIES` | 空 | 可信反向代理 IP/CIDR（逗号分隔），用于识别真实客户端 IP 限流 |

## HTTPS / TLS 配置

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `TLS_ENABLED` | `false` | 设为 `true` 启用原生 HTTPS |
| `TLS_SELF_SIGNED` | `true` | 证书缺失 / 过期 / `TLS_HOSTS` 变更时自动签发 ECDSA 自签证书 |
| `TLS_CERT_FILE` | `./data/certs/server.crt` | 外部或自签证书路径（PEM） |
| `TLS_KEY_FILE` | `./data/certs/server.key` | 外部或自签私钥路径（PEM） |
| `TLS_HOSTS` | 空 | 自签证书额外 SAN 域名或 IP（逗号分隔） |
| `HTTP_PORT` | 空 | 额外开启的 HTTP 端口，将流量 301 重定向到 HTTPS（`/api/health` 直接返回 `OK`） |
| `TLS_REDIRECT_PORT` | 同 `PORT` | HTTP→HTTPS 重定向目标对外端口（如端口映射 `-p 8443:3958` 时填 `8443`） |
| `NODE_TLS_INSECURE` | `false` | 跨节点调用跳过证书校验（自签 HTTPS 集群） |
| `NODE_CA_FILE` | 空 | 跨节点调用额外信任的私有 CA 证书路径 |

## 在线更新配置

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `RABBIT_UPDATE_CHECK_DISABLED` | `false` | 设为 `true` 禁用在线更新检查（不发起外网清单请求） |
| `RABBIT_UPDATE_MANIFEST_MIRROR_URL` | jsDelivr | 清单镜像源，设为 `off` 仅从 GitHub 直连 |
| `RABBIT_UPDATE_DOWNLOAD_PROXY` | 空 | 可选 GitHub 下载加速前缀（如 `https://ghfast.top/`），下载后仍严格校验 SHA-256 |
| `RABBIT_UPDATE_DIR` | `./data/update` | 在线更新临时包与脚本私有工作目录（`0700` 权限） |
| `RABBIT_UPDATE_PUBLIC_KEY` | 空 | 可选 Ed25519 公钥（Base64/Hex），配置后强制校验更新清单离线签名 |
