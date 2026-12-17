import { defineConfig, normalizePath, transformWithEsbuild, type Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'
import { resolve } from 'path'
import AutoImport from 'unplugin-auto-import/vite'
import Components from 'unplugin-vue-components/vite'

// https://vite.dev/config/
// 后端默认 HTTP。后端以 TLS_ENABLED=true 启动时，用 RABBIT_DEV_BACKEND=https://localhost:3958 覆盖。
const backendTarget = process.env.RABBIT_DEV_BACKEND ?? 'http://localhost:3958'
const wsTarget = backendTarget.replace(/^http/, 'ws')

// esbuild 同时降级并压缩 xterm 6 的 ||= 会丢失 requestMode 的局部变量，导致 vi 卡住。
// 让 Vite 解析实际入口（包含别名），在生产压缩之前单独降级逻辑赋值。
function xtermModeQueries(): Plugin {
  let entry: string
  const modulePath = (id: string) => normalizePath(id.split(/[?#]/, 1)[0])

  return {
    name: 'xterm-mode-queries',
    apply: 'build',
    enforce: 'pre',
    async buildStart() {
      const resolved = await this.resolve('@xterm/xterm')
      if (!resolved || resolved.external) this.error('Cannot resolve the bundled @xterm/xterm entry')
      entry = modulePath(resolved.id)
    },
    transform(code, id) {
      if (modulePath(id) !== entry) return
      return transformWithEsbuild(code, id, {
        loader: 'js',
        supported: { 'logical-assignment': false },
      })
    },
  }
}

export default defineConfig({
  plugins: [
    xtermModeQueries(),
    vue(),
    tailwindcss(),
    AutoImport({
      imports: ['vue', 'vue-router', 'pinia'],
      dts: 'src/auto-imports.d.ts',
    }),
    Components({
      globs: ['src/components/**/*.vue', 'src/features/*/components/**/*.vue', 'src/layouts/components/**/*.vue'],
      dts: 'src/components.d.ts',
    }),
  ],
  resolve: {
    alias: {
      '@': resolve(__dirname, 'src'),
    },
  },
  server: {
    port: 3000,
    proxy: {
      '/api': {
        target: backendTarget,
        changeOrigin: true,
        secure: false,
      },
      '/ws': {
        target: wsTarget,
        ws: true,
        secure: false,
      },
    },
  },
  build: {
    // 输出到 backend/dist 目录，供 Go 后端嵌入
    outDir: '../backend/.dist',
    emptyOutDir: true,
    // 优化打包体积
    rollupOptions: {
      output: {
        // 分离第三方库，优化缓存
        manualChunks: {
          'vue-vendor': ['vue', 'vue-router', 'pinia'],
          'ui-vendor': ['reka-ui', 'lucide-vue-next', 'vue-sonner'],
          'chart-core': ['echarts/core'],
          'xterm': ['@xterm/xterm', '@xterm/addon-fit', '@xterm/addon-web-links'],
        },
        // 优化资源文件命名
        chunkFileNames: 'assets/[name]-[hash].js',
        entryFileNames: 'assets/[name]-[hash].js',
        assetFileNames: 'assets/[name]-[hash].[ext]',
      },
    },
    // 启用 CSS 代码分割
    cssCodeSplit: true,
    // 设置 chunk 大小警告阈值 (500KB)
    chunkSizeWarningLimit: 500,
    // 压缩选项
    minify: 'esbuild',
    // 生成 sourcemap 用于调试（生产环境可设为 false）
    sourcemap: false,
    // 目标浏览器
    target: 'es2015',
  },
})

