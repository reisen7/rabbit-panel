---
layout: home

hero:
  name: Rabbit Panel
  text: 极致轻量的 AI 智能容器运维面板
  tagline: Go 单二进制 · 前端内嵌 · 零外部数据库。一个面板统一管理多台主机 Docker、Web SSH、AI 助手与容器异常实时告警。
  image:
    light: /logo-light.svg
    dark: /logo-dark.svg
    alt: Rabbit Panel
  actions:
    - theme: brand
      text: 快速开始
      link: /guide/getting-started
    - theme: alt
      text: 多节点集群
      link: /guide/multi-node
    - theme: alt
      text: GitHub 仓库
      link: https://github.com/reisen7/rabbit-panel

features:
  - icon: ⚡
    title: 轻量自包含，单二进制即开即用
    details: Go 1.25 + 内嵌 Vue 3 + 无 CGO SQLite（WAL 模式），无需外接 MySQL/Redis；支持 amd64 / arm64 / armv7，树莓派、NAS 与小内存 VPS 均流畅运行。
  - icon: 🐳
    title: Docker 全栈运维直达容器
    details: 完整管理容器、镜像、网络、存储卷、Compose、仓库认证与 daemon.json；内置 Web 终端、Logs Pro 彩色实时日志（ANSI 高亮 / 级别筛选 / .log 导出 / 只读 AI 诊断）、配置导出（Compose / docker run）、多选批量操作与容器文件浏览器。
  - icon: 🌐
    title: Master / Worker 多节点拓扑与 Web SSH
    details: 一套面板统一管理多台宿主机，仪表盘实时展示节点拓扑与资源指标；支持节点一键切换、跨节点容器调度，并内置加密凭证的 Web SSH 终端与 SFTP 文件管理。
  - icon: 🤖
    title: AI 运维助手与微信远程控制
    details: 内置 OpenAI / Anthropic / Gemini / Grok / DeepSeek / GLM 模板一键填充，危险操作强制面板二次确认；容器日志与告警历史支持一键只读 AI 诊断（零工具执行、前后端密钥脱敏），并支持扫码绑定微信远程查状态。
  - icon: 🔔
    title: 本机 / 多节点容器异常实时告警
    details: 实时监听 Master 与所有 Worker 节点的 Docker 事件，支持非零退出、OOM、健康检查失败、频繁重启与恢复通知，配合冷却去重、Showdoc 微信推送与可一键 AI 诊断的 SQLite 告警历史。
  - icon: 🔐
    title: 纵深安全设计与原生 HTTPS
    details: 首次启动随机强密码 + 强制改密、HttpOnly Cookie、按需验证码与登录限流、v2 防重放节点认证、SSH 主机指纹 TOFU 校验、原生一键自签或外部 HTTPS 证书。
  - icon: 🚀
    title: 容器运维增强与本地洞察
    details: 多选批量启停 / 重启 / 删除容器（含面板自身容器保护），一键导出 Compose 或 docker run（默认脱敏、可原子保存为新项目）；仪表盘展示高负载 Top 5 与纯规则安全与资源体检（零 LLM 开销）。
  - icon: 🧾
    title: Compose 协作、审计日志与命令面板
    details: Compose 支持 docker-compose.yml 与 .env 协同编辑、实时 YAML 语法与未定义变量检查及密钥脱敏预览；SQLite 操作审计滚动保留最近 1,000 条无密钥记录；全局 Ctrl+K / Cmd+K 命令面板快速跳转页面、容器、项目、节点与操作。
---

<HomeShowcase lang="zh" />
