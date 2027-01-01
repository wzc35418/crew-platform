import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';

// Tauri 2 expects a fixed dev server port and a relative-free dist served from
// the app's custom protocol. Keep `strictPort` so `tauri dev` fails loudly
// instead of loading a random port.
export default defineConfig({
  plugins: [react()],
  clearScreen: false,
  server: {
    port: 5173,
    strictPort: true,
    watch: {
      // Rust sources are rebuilt by cargo, not Vite.
      ignored: ['**/src-tauri/**'],
    },
  },
  build: {
    // WebView2 on Windows supports modern ES; keep the build conservative.
    target: 'es2020',
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: false,
  },
  test: {
    environment: 'node',
    include: ['src/**/*.test.ts'],
  },
});
