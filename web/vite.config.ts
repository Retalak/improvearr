import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// In dev, run the Go server on :7979 and `npm run dev`; API calls are proxied.
export default defineConfig({
  plugins: [react()],
  build: { outDir: '../internal/web/dist/app', emptyOutDir: true },
  server: {
    proxy: { '/api': 'http://localhost:7979' },
  },
})
