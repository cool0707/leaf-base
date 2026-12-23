import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [react()],
  // 開発時は Go サーバーへ中継する。Origin を書き換えないと CSRF 対策で拒否される
  server: { proxy: { '/api': { target: 'http://localhost:8080', headers: { origin: 'http://localhost:8080' }, changeOrigin: true } } },
})
