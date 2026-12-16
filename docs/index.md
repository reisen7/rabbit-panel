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
    details: 完整管理容器、镜像、网络、存储卷、Compose、仓库认证与 daemon.json；内置容器 Web 终端、流式实时日志、容器文件浏览器（在线编辑 / 打包下载）与镜像搜索。
  - icon: 🌐
    title: Master / Worker 多节点拓扑与 Web SSH
    details: 一套面板统一管理多台宿主机，仪表盘实时展示节点拓扑与资源指标；支持节点一键切换、跨节点容器调度，并内置加密凭证的 Web SSH 终端与 SFTP 文件管理。
  - icon: 🤖
    title: AI 运维助手与微信远程控制
    details: 内置 OpenAI / Anthropic / Gemini / Grok / DeepSeek / GLM 模板一键填充，危险操作强制面板二次确认，并支持扫码绑定微信随时随地远程查状态。
  - icon: 🔔
    title: 本机 / 多节点容器异常实时告警
    details: 实时监听 Master 与所有 Worker 节点的 Docker 事件，支持非零退出、OOM、健康检查失败、频繁重启与恢复通知，配合冷却去重、Showdoc 微信推送与 SQLite 告警历史。
  - icon: 🔐
    title: 纵深安全设计与原生 HTTPS
    details: 首次启动随机强密码 + 强制改密、HttpOnly Cookie、按需验证码与登录限流、v2 防重放节点认证、SSH 主机指纹 TOFU 校验、原生一键自签或外部 HTTPS 证书。
---

<HomeShowcase lang="zh" />
