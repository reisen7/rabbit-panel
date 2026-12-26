import { defineConfig } from 'vitepress'

const base = process.env.DOCS_BASE || '/rabbit-panel/'

export default defineConfig({
  title: 'Rabbit Panel',
  base,
  cleanUrls: true,
  lastUpdated: true,
  appearance: 'dark',

  head: [
    ['link', { rel: 'icon', type: 'image/svg+xml', href: `${base}logo-light.svg` }],
    ['meta', { name: 'theme-color', content: '#10b981' }],
    ['meta', { property: 'og:type', content: 'website' }],
    ['meta', { property: 'og:title', content: 'Rabbit Panel — 极致轻量的 AI 智能容器运维面板' }],
    ['meta', { property: 'og:description', content: 'Go 单二进制 + Vue 3 前端内嵌 + SQLite 本地存储，支持多节点管理、Web SSH、AI 助手与容器异常实时告警。' }],
  ],

  themeConfig: {
    logo: {
      light: '/logo-light.svg',
      dark: '/logo-dark.svg',
      alt: 'Rabbit Panel',
    },
    search: {
      provider: 'local',
      options: {
        locales: {
          root: {
            translations: {
              button: { buttonText: '搜索文档', buttonAriaLabel: '搜索文档' },
              modal: {
                noResultsText: '没有找到相关结果',
                resetButtonTitle: '清除搜索条件',
                footer: { selectText: '选择', navigateText: '切换', closeText: '关闭' },
              },
            },
          },
        },
      },
    },
    socialLinks: [
      { icon: 'github', link: 'https://github.com/reisen7/rabbit-panel' },
    ],
  },

  locales: {
    root: {
      label: '简体中文',
      lang: 'zh-CN',
      description: '极致轻量的 AI 智能容器运维面板 — 单二进制、多节点、AI 运维、实时告警',
      themeConfig: {
        nav: [
          { text: '首页', link: '/' },
          { text: '快速开始', link: '/guide/getting-started' },
          { text: '多节点集群', link: '/guide/multi-node' },
          { text: 'AI 与告警', link: '/guide/ai-agent' },
          { text: '环境变量', link: '/reference/env' },
          { text: '更新日志', link: 'https://github.com/reisen7/rabbit-panel/releases' },
          { text: 'Docker Hub', link: 'https://hub.docker.com/r/reisen7/rabbit-panel' },
        ],
        sidebar: {
          '/guide/': [
            {
              text: '开始使用',
              items: [
                { text: '快速开始', link: '/guide/getting-started' },
                { text: '多节点集群部署', link: '/guide/multi-node' },
                { text: 'HTTPS 与安全架构', link: '/guide/https-security' },
              ],
            },
            {
              text: '特色功能',
              items: [
                { text: 'AI 运维助手与微信联动', link: '/guide/ai-agent' },
                { text: '容器异常实时告警', link: '/guide/alerts' },
                { text: '容器运维与诊断', link: '/guide/container-ops' },
                { text: 'Compose 协作与效率工具', link: '/guide/workflow-tools' },
              ],
            },
            {
              text: '参考与支持',
              items: [
                { text: '环境变量参考', link: '/reference/env' },
                { text: '常见问题', link: '/guide/faq' },
                { text: '更新日志', link: 'https://github.com/reisen7/rabbit-panel/releases' },
              ],
            },
          ],
          '/reference/': [
            {
              text: '参考与支持',
              items: [
                { text: '环境变量参考', link: '/reference/env' },
                { text: '快速开始', link: '/guide/getting-started' },
                { text: 'HTTPS 与安全架构', link: '/guide/https-security' },
                { text: '常见问题', link: '/guide/faq' },
              ],
            },
          ],
        },
        outline: { label: '本页目录', level: [2, 3] },
        docFooter: { prev: '上一页', next: '下一页' },
        lastUpdated: { text: '最后更新' },
        returnToTopLabel: '返回顶部',
        sidebarMenuLabel: '菜单',
        darkModeSwitchLabel: '主题切换',
        footer: {
          message: '基于 MIT 协议开源 · 单二进制轻量容器运维面板',
          copyright: 'Copyright © 2025-present Rabbit Panel (reisen7)',
        },
      },
    },

    en: {
      label: 'English',
      lang: 'en-US',
      link: '/en/',
      description: 'Ultra-lightweight AI-powered Docker management panel — single binary, multi-node, real-time alerts',
      themeConfig: {
        nav: [
          { text: 'Home', link: '/en/' },
          { text: 'Get Started', link: '/en/guide/getting-started' },
          { text: 'Multi-Node', link: '/en/guide/multi-node' },
          { text: 'AI & Alerts', link: '/en/guide/ai-agent' },
          { text: 'Env Reference', link: '/en/reference/env' },
          { text: 'Changelog', link: 'https://github.com/reisen7/rabbit-panel/releases' },
          { text: 'Docker Hub', link: 'https://hub.docker.com/r/reisen7/rabbit-panel' },
        ],
        sidebar: {
          '/en/guide/': [
            {
              text: 'Getting Started',
              items: [
                { text: 'Quick Start', link: '/en/guide/getting-started' },
                { text: 'Multi-Node Cluster', link: '/en/guide/multi-node' },
                { text: 'HTTPS & Security', link: '/en/guide/https-security' },
              ],
            },
            {
              text: 'Core Features',
              items: [
                { text: 'AI Assistant & WeChat', link: '/en/guide/ai-agent' },
                { text: 'Real-Time Container Alerts', link: '/en/guide/alerts' },
                { text: 'Container Ops & Diagnosis', link: '/en/guide/container-ops' },
                { text: 'Compose Workflow & Efficiency', link: '/en/guide/workflow-tools' },
              ],
            },
            {
              text: 'Reference',
              items: [
                { text: 'Environment Variables', link: '/en/reference/env' },
                { text: 'FAQ', link: '/en/guide/faq' },
                { text: 'Changelog', link: 'https://github.com/reisen7/rabbit-panel/releases' },
              ],
            },
          ],
          '/en/reference/': [
            {
              text: 'Reference',
              items: [
                { text: 'Environment Variables', link: '/en/reference/env' },
                { text: 'Quick Start', link: '/en/guide/getting-started' },
                { text: 'HTTPS & Security', link: '/en/guide/https-security' },
                { text: 'FAQ', link: '/en/guide/faq' },
              ],
            },
          ],
        },
        footer: {
          message: 'Released under the MIT License · Single-binary Docker Management Panel',
          copyright: 'Copyright © 2025-present Rabbit Panel (reisen7)',
        },
      },
    },
  },
})
