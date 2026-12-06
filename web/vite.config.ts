import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// Vendor chunks are split so an application deploy does not invalidate the
// large, rarely changing libraries in the browser cache. The panel serves
// /assets/ with immutable caching, so this directly cuts repeat visits.
function vendorChunk(id: string): string | undefined {
  if (!id.includes('node_modules')) return undefined
  if (id.includes('echarts') || id.includes('zrender')) return 'vendor-echarts'
  if (id.includes('element-plus') || id.includes('@element-plus')) return 'vendor-element'
  if (id.includes('@xterm')) return 'vendor-xterm'
  if (id.includes('vue-router') || id.includes('/@vue/') || id.includes('/vue/')) return 'vendor-vue'
  return 'vendor'
}

export default defineConfig({
  // Keep the browser's Host so Go can verify the Origin of writes.
  server: { proxy: { '/api/': { target: 'http://127.0.0.1:8080', changeOrigin: false } } },
  build: {
    // The panel targets current browsers; the project's own Node is 22+.
    target: 'es2022',
    // Element Plus ships one stylesheet imported once, so the per-chunk CSS
    // budget stays under this even before on-demand component imports.
    chunkSizeWarningLimit: 900,
    rollupOptions: {
      output: { manualChunks: vendorChunk },
    },
  },
  plugins: [
    vue(),
    {
      name: 'installed-updater-compatibility',
      generateBundle: {
        order: 'post',
        handler(_, bundle) {
          // Previously installed updaters check for both documents before activating a release.
          const entry = bundle['index.html']
          if (!entry || entry.type !== 'asset') this.error('Missing application HTML')
          for (const fileName of ['pages/login.html', 'pages/admin.html']) {
            this.emitFile({ type: 'asset', fileName, source: entry.source })
          }
        },
      },
    },
  ],
})
