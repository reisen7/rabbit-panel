<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { withBase } from 'vitepress'

const props = withDefaults(defineProps<{ lang?: 'zh' | 'en' }>(), {
  lang: 'zh',
})

const activeTab = ref<'docker' | 'script' | 'compose'>('docker')
const copied = ref(false)
const previewShot = ref<{ src: string; title: string } | null>(null)

const isEn = computed(() => props.lang === 'en')

const pillars = computed(() =>
  isEn.value
    ? [
        { value: 'Single Binary', label: 'Go + Embedded Vue 3, Zero External DB' },
        { value: 'amd64 / ARM', label: 'Runs Smoothly on 4GB+ VPS, NAS & Pi' },
        { value: 'Master / Worker', label: 'Multi-Node Topology + Web SSH & SFTP' },
        { value: 'AI + Alerts', label: 'LLM Tool Calling, WeChat Bot & Push Alerts' },
      ]
    : [
        { value: '单二进制交付', label: 'Go + 内嵌前端 + SQLite，零外部数据库' },
        { value: '全架构轻量化', label: '支持 amd64 / arm64 / armv7，小内存轻松跑' },
        { value: '多节点 + SSH', label: 'Master / Worker 集群拓扑与内置 Web SSH/SFTP' },
        { value: 'AI + 实时告警', label: '多模型助手、微信远程运维与容器异常自动推送' },
      ]
)

const installTabs = computed(() => [
  {
    id: 'docker' as const,
    label: isEn.value ? 'Docker (Recommended)' : 'Docker（推荐）',
    code: `docker run -d \\
  --name rabbit-panel \\
  --restart unless-stopped \\
  -p 3958:3958 \\
  -v /var/run/docker.sock:/var/run/docker.sock \\
  -v /opt/rabbit-panel/compose_projects:/app/compose_projects \\
  -v /opt/rabbit-panel/data:/app/data \\
  -e TZ=Asia/Shanghai \\
  reisen7/rabbit-panel:latest`,
  },
  {
    id: 'script' as const,
    label: isEn.value ? 'One-Line Script (systemd)' : '一键脚本（systemd）',
    code: `curl -fsSL https://raw.githubusercontent.com/reisen7/rabbit-panel/main/install.sh | bash`,
  },
  {
    id: 'compose' as const,
    label: 'Docker Compose',
    code: `git clone https://github.com/reisen7/rabbit-panel.git
cd rabbit-panel
docker compose -f docker-compose.deploy.yml up -d`,
  },
])

const currentCode = computed(
  () => installTabs.value.find((item) => item.id === activeTab.value)?.code || ''
)

const screenshots = computed(() => {
  const items = isEn.value
    ? [
        { file: 'image.png', title: 'Dashboard & Multi-Node Topology' },
        { file: 'image-1.png', title: 'Containers, Live Logs & Web Terminal' },
        { file: 'image-2.png', title: 'Image Management & Quick Run' },
        { file: 'image-3.png', title: 'Docker Compose Visual Orchestration' },
        { file: 'image-4.png', title: 'Multi-Node Management & Web SSH / SFTP' },
        { file: 'image-6.png', title: 'AI Operations Assistant with Safety Confirm' },
        { file: 'image-5.png', title: 'AI Provider Presets & WeChat Bot' },
        { file: 'image-8.png', title: 'Docker Networks Management' },
        { file: 'image-7.png', title: 'Docker Daemon Config Editor' },
      ]
    : [
        { file: 'image.png', title: '仪表盘首页与多节点拓扑' },
        { file: 'image-1.png', title: '容器管理、实时日志与 Web 终端' },
        { file: 'image-2.png', title: '镜像管理与一键启动' },
        { file: 'image-3.png', title: 'Compose 项目编排与流式日志' },
        { file: 'image-4.png', title: '多节点管理与内置 Web SSH / SFTP' },
        { file: 'image-6.png', title: 'AI 智能运维助手（危险操作二次确认）' },
        { file: 'image-5.png', title: '多模型模板配置与微信扫码远程运维' },
        { file: 'image-8.png', title: 'Docker 网络管理' },
        { file: 'image-7.png', title: 'Docker daemon.json 可视化配置' },
      ]
  return items.map((item) => ({
    src: withBase(`/images/${item.file}`),
    title: item.title,
  }))
})

async function copyCode() {
  try {
    await navigator.clipboard.writeText(currentCode.value)
    copied.value = true
    setTimeout(() => {
      copied.value = false
    }, 1800)
  } catch {
    copied.value = false
  }
}

function handleKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    previewShot.value = null
  }
}

onMounted(() => window.addEventListener('keydown', handleKeydown))
onUnmounted(() => window.removeEventListener('keydown', handleKeydown))
</script>

<template>
  <section class="rp-showcase">
    <div class="rp-pillars">
      <div v-for="item in pillars" :key="item.value" class="rp-pillar">
        <div class="rp-pillar-value">{{ item.value }}</div>
        <div class="rp-pillar-label">{{ item.label }}</div>
      </div>
    </div>

    <div class="rp-section-head">
      <h2 class="rp-section-title">
        {{ isEn ? 'Deploy in 30 Seconds' : '30 秒快速部署' }}
      </h2>
      <p class="rp-section-sub">
        {{
          isEn
            ? 'Listens on port 3958 by default. Random initial password is printed in startup logs and backed up to data/secrets.env.'
            : '默认监听 3958 端口。首次启动时，系统会随机生成初始密码，写入启动日志并备份到 data/secrets.env。'
        }}
      </p>
    </div>

    <div class="rp-install-card">
      <div class="rp-install-tabs">
        <div class="rp-tab-group">
          <button
            v-for="tab in installTabs"
            :key="tab.id"
            type="button"
            class="rp-tab-btn"
            :class="{ active: activeTab === tab.id }"
            @click="activeTab = tab.id"
          >
            {{ tab.label }}
          </button>
        </div>
        <button type="button" class="rp-copy-btn" @click="copyCode">
          {{ copied ? (isEn ? 'Copied!' : '已复制') : (isEn ? 'Copy' : '复制命令') }}
        </button>
      </div>
      <pre class="rp-code-pre"><code>{{ currentCode }}</code></pre>
      <div class="rp-install-note">
        {{
          isEn
            ? 'Tip: Add -e TLS_ENABLED=true for native HTTPS (auto self-signed ECDSA cert) or -e ADMIN_PASSWORD=YourStrongPass to set a custom initial password.'
            : '提示：添加 -e TLS_ENABLED=true 即可一键开启原生 HTTPS（自动签发自签证书），或通过 -e ADMIN_PASSWORD=你的密码 指定初始密码。'
        }}
      </div>
    </div>

    <div class="rp-section-head">
      <h2 class="rp-section-title">
        {{ isEn ? 'Interface Preview' : '界面实机预览' }}
      </h2>
      <p class="rp-section-sub">
        {{
          isEn
            ? 'Click any screenshot to zoom in. Powered by Vue 3 + Tailwind CSS 4 + shadcn-vue.'
            : '点击任意截图可放大查看。基于 Vue 3 + Tailwind CSS 4 + shadcn-vue 打造，支持亮/暗双主题与中英双语。'
        }}
      </p>
    </div>

    <div class="rp-gallery">
      <div
        v-for="shot in screenshots"
        :key="shot.src"
        class="rp-shot"
        @click="previewShot = shot"
      >
        <img :src="shot.src" :alt="shot.title" loading="lazy" />
        <div class="rp-shot-caption">{{ shot.title }}</div>
      </div>
    </div>

    <Teleport to="body">
      <div v-if="previewShot" class="rp-lightbox" @click="previewShot = null">
        <img :src="previewShot.src" :alt="previewShot.title" />
        <div class="rp-lightbox-title">{{ previewShot.title }}</div>
      </div>
    </Teleport>
  </section>
</template>
