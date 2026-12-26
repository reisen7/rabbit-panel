---
layout: home

hero:
  name: Rabbit Panel
  text: Ultra-Lightweight AI Docker Panel
  tagline: Single Go binary · Embedded Vue 3 · Zero external database. Manage multi-node Docker hosts, Web SSH, AI operations, and real-time container alerts in one clean interface.
  image:
    light: /logo-light.svg
    dark: /logo-dark.svg
    alt: Rabbit Panel
  actions:
    - theme: brand
      text: Get Started
      link: /en/guide/getting-started
    - theme: alt
      text: Multi-Node Cluster
      link: /en/guide/multi-node
    - theme: alt
      text: GitHub
      link: https://github.com/reisen7/rabbit-panel

features:
  - icon: ⚡
    title: Self-Contained Single Binary
    details: Go 1.25 + embedded Vue 3 + CGO-free SQLite (WAL mode). No MySQL or Redis required. Runs smoothly on amd64, arm64, armv7, Raspberry Pi, NAS, and small VPS.
  - icon: 🐳
    title: Full Docker Stack Operations
    details: Manage containers, images, networks, volumes, Compose projects, registries, and daemon.json—with Web terminal, Logs Pro (ANSI highlighting, level filters, .log export, read-only AI diagnosis), config export (Compose / docker run), multi-select batch actions, and file browser.
  - icon: 🌐
    title: Multi-Node Master / Worker & Web SSH
    details: Control multiple Docker hosts from one dashboard with live node topology, one-click node switching, scheduling, plus built-in Web SSH & SFTP with TOFU host key verification.
  - icon: 🤖
    title: AI Assistant & WeChat Remote Ops
    details: Built-in presets for OpenAI, Anthropic, Gemini, Grok, DeepSeek, and GLM. Dangerous actions require explicit panel confirmation; one-click read-only AI diagnosis in logs and alert history (zero tool execution, client/server secret redaction), plus WeChat mobile monitoring.
  - icon: 🔔
    title: Real-Time Container Anomaly Alerts
    details: Watches Docker events across Master and all Workers for non-zero exits, OOMKilled, unhealthy checks, restart storms, and recoveries—with cooldowns, Showdoc push, and SQLite alert history with one-click AI diagnosis.
  - icon: 🔐
    title: Defense-in-Depth & Native HTTPS
    details: Random initial password + forced rotation, HttpOnly cookies, adaptive CAPTCHA and login rate limiting, replay-protected v2 node HMAC auth, and one-flag native HTTPS with auto ECDSA certs.
  - icon: 🚀
    title: Container Ops & Local Insights
    details: Multi-select batch start / stop / restart / delete with panel self-protection; export containers to Compose or docker run with default secret masking and atomic save as a new project; dashboard Top 5 CPU / memory ranking and zero-LLM security & resource health audit.
  - icon: 🧾
    title: Compose Workflow, Audit Log & Command Palette
    details: Co-edit docker-compose.yml and .env with real-time YAML syntax checks, undefined variable warnings, and secret-masked preview; rolling 1,000-row secret-free SQLite audit log; global Ctrl+K / Cmd+K palette across pages, containers, projects, nodes, and actions.
---

<HomeShowcase lang="en" />
