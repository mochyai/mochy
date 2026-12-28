import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig({
  base: './',
  plugins: [vue(), tailwindcss()],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  build: {
    outDir: 'dist-motion-lab',
    rollupOptions: {
      input: {
        frame: fileURLToPath(new URL('./chat-motion-lab-frame.html', import.meta.url)),
        cursor: fileURLToPath(new URL('./cursor-exit.html', import.meta.url)),
        blink: fileURLToPath(new URL('./cursor-blink.html', import.meta.url)),
        chat: fileURLToPath(new URL('./chat-motion-lab.html', import.meta.url)),
        layers: fileURLToPath(new URL('./layers-preview.html', import.meta.url)),
      },
    },
  },
})
