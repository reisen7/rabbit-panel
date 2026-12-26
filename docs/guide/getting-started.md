# 快速开始

Rabbit Panel 默认监听 `3958` 端口（默认 HTTP，设置 `TLS_ENABLED=true` 即可启用 HTTPS），零外部数据库依赖，最快 30 秒即可完成部署。

::: tip 首次登录
输入**密码**即可登录。同一 IP 连续输错 3 次密码后，请按提示填写图片验证码。首次启动时，系统默认随机生成 16 位初始密码，可通过以下方式查看：
- **Docker 部署**：执行 `docker logs rabbit-panel` 查看启动日志里的初始密码
- **systemd 部署**：执行 `journalctl -u rabbit-panel | grep -A3 '初始.*密码（仅首次启动生成）'`
- **数据目录备份**：查看 `cat /opt/rabbit-panel/data/secrets.env` 中的 `INITIAL_ADMIN_PASSWORD`

如需自定义初始密码，可设置环境变量 `ADMIN_PASSWORD`（至少 8 位）。**首次登录后强制修改密码**，改密成功后初始密码备份会自动从 `secrets.env` 清除。
:::

## 方式一：Docker 部署（推荐）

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

启动后访问 `http://<服务器IP>:3958`。

## 方式二：Docker Compose

```bash
git clone https://github.com/reisen7/rabbit-panel.git
cd rabbit-panel
docker compose -f docker-compose.deploy.yml up -d
```

## 方式三：一键脚本（Linux systemd）

适合直接安装在宿主机上作为后台服务运行：

```bash
curl -fsSL https://raw.githubusercontent.com/reisen7/rabbit-panel/main/install.sh | bash
```

自定义配置直接写入数据目录 `./data/secrets.env`，重启服务即可生效：

```bash
systemctl restart rabbit-panel
```

## 方式四：直接运行单二进制

前往 [GitHub Releases](https://github.com/reisen7/rabbit-panel/releases) 下载对应架构（`amd64` / `arm64` / `armv7` / `windows`）的可执行文件：

```bash
chmod +x rabbit-panel-linux-amd64
./rabbit-panel-linux-amd64
```

首次启动会自动生成 `JWT_SECRET` 和 `NODE_SECRET` 并以 `0600` 权限持久化到 `./data/secrets.env`，后续重启不会丢失登录态。

需要自定义监听端口或开启 HTTPS 时，追加到同目录 `data/secrets.env`：

```ini
TLS_ENABLED=true
PORT=3958
```

## 上手速览

- **仪表盘**：展示高负载容器 Top 5（CPU / 内存切换）与纯规则安全与资源体检，可直接跳转到容器日志、镜像或存储卷。
- **容器页**：支持 Logs Pro 彩色日志与 `.log` 导出、一键只读 AI 诊断、导出 Compose / `docker run` 配置，以及多选批量启停 / 重启 / 删除（详见[容器运维与诊断](/guide/container-ops)）。
- **效率入口**：按 `Ctrl+K`（macOS `Cmd+K`）打开全局命令面板快速跳转页面、容器、Compose 项目、节点或执行操作；右上角用户菜单可打开 **操作审计日志**（详见[Compose 协作与效率工具](/guide/workflow-tools)）。

## 从源码构建

环境要求：Go `1.25+`、Node.js `>= 20.19`。

```bash
git clone https://github.com/reisen7/rabbit-panel.git
cd rabbit-panel

./rabbit.sh build                  # 编译前端 + 当前架构后端
./rabbit.sh build all              # 交叉编译 amd64 / arm64 / armv7
./rabbit.sh build --skip-frontend  # 跳过前端，复用已有 backend/.dist
```
