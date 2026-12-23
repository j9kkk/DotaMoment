import fs from 'node:fs';
import path from 'node:path';
import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig } from 'vitest/config';

const outDir = process.env.VITE_OUT_DIR || '../web/dist';

function preserveKeepFile() {
  let resolvedOutDir = '';
  return {
    name: 'preserve-keep-file',
    apply: 'build' as const,
    configResolved(config: { root: string; build: { outDir: string } }) {
      resolvedOutDir = path.resolve(config.root, config.build.outDir);
    },
    closeBundle() {
      if (!resolvedOutDir || process.env.VITEST) return;
      fs.mkdirSync(resolvedOutDir, { recursive: true });
      const keepPath = path.join(resolvedOutDir, '.keep');
      if (!fs.existsSync(keepPath)) {
        fs.writeFileSync(keepPath, '');
      }
    },
  };
}

export default defineConfig({
  plugins: [tailwindcss(), react(), preserveKeepFile()],
  build: {
    outDir,
    emptyOutDir: true,
    sourcemap: false,
  },
  server: {
    port: 5173,
    proxy: {
      '/api': 'http://127.0.0.1:8080',
      '/healthz': 'http://127.0.0.1:8080',
      '/readyz': 'http://127.0.0.1:8080',
    },
  },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: './src/test/setup.ts',
    css: false,
  },
});
