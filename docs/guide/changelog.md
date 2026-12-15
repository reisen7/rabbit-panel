# 更新日志

完整提交记录与历史版本请查阅 GitHub 仓库的 [CHANGELOG.md](https://github.com/reisen7/rabbit-panel/blob/main/.doc/CHANGELOG.md) 与 [Releases](https://github.com/reisen7/rabbit-panel/releases)。

## v2.3.8 (2026-12-15)

### 新增与增强

- **容器异常实时告警引擎**：新增本机 Master 与多节点 Worker 的 Docker `events` 实时监听、非零退出/OOM/不健康/频繁重启/恢复规则引擎、冷却去重、Showdoc 微信推送以及 SQLite 告警推送历史界面。
- **官方中英双语文档站**：新增基于 VitePress 的宣传官网与运维文档站，支持 GitHub Pages 自动发布并与在线更新清单共存。
- **AI 助手体验优化**：区分「已连接 / 未启用 / 未配置」真实状态徽章，未启用或配置不全时给出直达设置页的友好引导。
- **顶栏与仪表盘体验优化**：重构窄屏/宽屏顶栏响应式排版（1024px–1920px 零重叠），恢复仪表盘内存/磁盘真实容量展示与单小数位仪表图精度。

### 安全加固

- **在线更新链加固**：更新目录迁至私有 `0700` 目录、消除 heredoc 命令注入、强制 HTTPS 与 GitHub 资产白名单、两阶段 SHA-256 校验与可选 Ed25519 清单签名校验。
- **AI Agent 权限与边界防护**：将创建容器、Compose 启动、启动容器、拉取镜像全面纳入二次确认，拦截宿主机路径挂载与特权逃逸参数，补齐 Compose 路径遍历校验与工具输出隔离。
- **多节点与 SSH 安全**：节点通信升级至请求绑定 + 单次 Nonce 的 v2 HMAC 认证；Master 读/写端点权限收紧；拨号期阻断内网元数据 SSRF；SSH/SFTP 落地 SQLite TOFU 主机指纹校验；敏感配置文件统一 `0600` 原子落盘。

### 可靠性与低内存性能

- **优雅关闭与资源复用**：统一管理 HTTP、Worker 心跳、事件监听、微信轮询、验证码与限流协程生命周期；跨节点 `http.Transport` 单例连接池复用；SQLite 开启 WAL + 单写连接 + `busy_timeout=5000`。
- **低内存优化**：容器日志全量改为流式逐行输出与 `stdcopy` 解帧（支持 TTY 与 >64KB 大帧）；容器目录下载修复为完整 `.tar` 流式透传；Linux 系统监控改用 `/proc/stat` 瞬时采样差值与 `syscall.Statfs`（零 `df` 子进程）；Compose 列表消除 N+1 查询。

### 升级注意

- **Master 与所有 Worker 必须同步升级到 v2.3.8**：节点通信升级为防重放 v2 签名令牌，新旧版本混用会导致节点认证失败。

---

## v2.3.7 (2026-12-04)

- 移除固定默认密码 `admin/admin`，首次启动随机生成 16 位强密码并备份至 `./data/secrets.env`（改密后自动清除），支持 `ADMIN_PASSWORD` 指定初始密码。
- 修复登录验证码字形缺失与易混淆字符，大幅提升验证码清晰度。

## v2.3.6 (2026-11-27)

- 新增右下角「镜像搜索」悬浮窗（支持毫秒镜像 / 官方源切换）、镜像收藏与 15 款「常用软件」一键预填。
- 重构节点认证与 AI 危险操作确认机制；登录态迁移至 `HttpOnly` Cookie；自动持久化密钥到 `./data/secrets.env`。

## v2.3.5 (2026-11-23)

- 前端整体迁移至 `shadcn-vue (Reka UI)` + `Tailwind CSS 4`，全新深色视觉与页面设置。
- 新增仪表盘多节点拓扑、内置 Web SSH 终端与 SFTP 文件浏览器、AI 多服务商模板一键填充。
