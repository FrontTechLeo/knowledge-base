import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

export default defineConfig({
  plugins: [react()],
  build: {
    target: 'esnext',
  },
  server: {
    port: 3800,
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:18180',
        changeOrigin: true,
      },
      '/healthz': {
        target: 'http://127.0.0.1:18180',
        changeOrigin: true,
      },
    },
  },
});
