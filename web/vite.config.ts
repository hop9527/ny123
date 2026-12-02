import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
export default defineConfig({
  // Keep the browser's Host so Go can verify the Origin of writes.
  server: { proxy: { '/api/': { target: 'http://127.0.0.1:8080', changeOrigin: false } } },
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
