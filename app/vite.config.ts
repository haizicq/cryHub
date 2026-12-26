import { defineConfig } from 'vite';
import uni from '@dcloudio/vite-plugin-uni';
import { fileURLToPath, URL } from 'node:url';

// uni-app 3 + Vue 3 + Vite 5。别名 @ -> src；wasm 走 Vite 内置 asset 处理。
export default defineConfig({
  plugins: [uni()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  optimizeDeps: {
    // libsodium / hash-wasm 含 wasm 内联 base64，交给 Vite 统一处理。
    exclude: ['libsodium-wrappers-sumo'],
  },
  build: {
    target: 'es2020',
    chunkSizeWarningLimit: 4096,
    commonjsOptions: {
      include: [/node_modules/],
    },
  },
  server: {
    fs: { strict: false },
  },
});
