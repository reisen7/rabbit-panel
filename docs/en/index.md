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
    details: Manage containers, images, networks, volumes, Compose projects, registries, and daemon.json—complete with Web terminal, streaming logs, file browser, and image search.
  - icon: 🌐
    title: Multi-Node Master / Worker & Web SSH
    details: Control multiple Docker hosts from one dashboard with live node topology, one-click node switching, scheduling, plus built-in Web SSH & SFTP with TOFU host key verification.
  - icon: 🤖
    title: AI Assistant & WeChat Remote Ops
    details: Built-in presets for OpenAI, Anthropic, Gemini, Grok, DeepSeek, and GLM. Dangerous actions require explicit panel confirmation; link WeChat for mobile monitoring on the go.
  - icon: 🔔
    title: Real-Time Container Anomaly Alerts
    details: Watches Docker events across Master and all Workers for non-zero exits, OOMKilled, unhealthy checks, restart storms, and recoveries—with cooldowns, Showdoc push, and alert history.
  - icon: 🔐
    title: Defense-in-Depth & Native HTTPS
    details: Random initial password + forced rotation, HttpOnly cookies, adaptive CAPTCHA and login rate limiting, replay-protected v2 node HMAC auth, and one-flag native HTTPS with auto ECDSA certs.
---

<HomeShowcase lang="en" />
