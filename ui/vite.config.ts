import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import path from 'node:path'
import fs from 'node:fs'

export default defineConfig({
  plugins: [
    react(),
    tailwindcss(),
    {
      name: 'preserve-dist-gitkeep',
      closeBundle() {
        const keepPath = path.resolve(__dirname, '../webui/dist/.gitkeep')
        fs.mkdirSync(path.dirname(keepPath), { recursive: true })
        if (!fs.existsSync(keepPath)) {
          fs.writeFileSync(keepPath, '')
        }
      },
    },
  ],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
  build: {
    outDir: path.resolve(__dirname, '../webui/dist'),
    emptyOutDir: true,
    target: 'es2022',
    sourcemap: false,
  },
  server: {
    port: 5173,
    proxy: {
      '/jsonrpc': {
        target: 'http://127.0.0.1:6800',
        ws: true,
        changeOrigin: true,
      },
      '/rpc': {
        target: 'http://127.0.0.1:6800',
        ws: true,
        changeOrigin: true,
      },
    },
  },
})
