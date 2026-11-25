import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// In dev, run the Go server on :7979 and `npm run dev`; API calls are proxied.
export default defineConfig({
  plugins: [react()],
  // Relative asset URLs, so the UI works under server.url_base. The Go server
  // adds a matching <base href> to index.html.
  base: './',
  build: { outDir: '../internal/web/dist/app', emptyOutDir: true },
  server: {
    proxy: { '/api': 'http://localhost:7979' },
  },
})
