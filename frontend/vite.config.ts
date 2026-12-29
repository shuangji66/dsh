import { defineConfig, type Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fileURLToPath, URL } from 'node:url'
import { readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { gzipSync } from 'node:zlib'

// The frontend is embedded into the Go binary at build time and served over the
// admin unix socket under a baseurl prefix fronted by nginx. The baseurl is NOT
// known at build time and must NOT be baked into the binary — it is resolved at
// runtime from the environment (HARNESS_ADMIN_BASEURL). So we build with a
// RELATIVE base (./assets/...), and the backend prepends the runtime baseurl
// to asset URLs when it serves index.html.
// 构建期为 assets 生成 .gz 兄弟文件（构建产物是 Go //go:embed 的，运行时不再压缩）。
// 后端的 spaHandler/serveBytes 在 Accept-Encoding 含 gzip 时直接发这份预压缩字节，
// 并带上 Vary: Accept-Encoding；未压缩的原始文件仍然保留给不支持 gzip 的客户端。
// 只压 hashed assets（js/css），不压 index.html（它每次要注入 <base>，不能预压缩）。
function precompressAssets(): Plugin {
  const assetsDir = fileURLToPath(new URL('./dist/assets', import.meta.url))
  return {
    name: 'harness-precompress-assets',
    apply: 'build',
    closeBundle() {
      let files: string[]
      try {
        files = readdirSync(assetsDir)
      } catch {
        return
      }
      for (const name of files) {
        if (!/\.(js|css)$/.test(name)) continue
        const file = join(assetsDir, name)
        const body = readFileSync(file)
        // 太小的文件压完反而更大（gzip 头尾 ~18B 起步，如 _plugin-vue_export-helper
        // 84B → 99B），而后端只要存在 .gz 就会优先发它 —— 小于 1KB 一律不生成。
        if (body.length < 1024) continue
        writeFileSync(file + '.gz', gzipSync(body, { level: 9 }))
      }
    }
  }
}

export default defineConfig({
  plugins: [vue(), precompressAssets()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url))
    }
  },
  base: './',
  // 将 src/public 目录作为 Vite 的静态资源根目录，使 callback.html 等文件被复制到 dist
  publicDir: 'src/public',
  build: {
    outDir: 'dist',
    emptyOutDir: true
  },
  optimizeDeps: {
    include: ['@trimjs/web-app']
  }
})
