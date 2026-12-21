import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

export default defineConfig({
  plugins: [react()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  build: { outDir: '../server/internal/webui/dist', emptyOutDir: true, chunkSizeWarningLimit: 800 },
  server: {
    proxy: { '/api': 'http://localhost:8080', '/v1': 'http://localhost:8080', '/metrics': 'http://localhost:8080' },
  },
  test: { environment: 'node' },
} as any)
