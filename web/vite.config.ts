import { mkdirSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { defineConfig, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';

const distDir = resolve(fileURLToPath(new URL('.', import.meta.url)), '../internal/web/dist');

function preserveDistGitkeep(): Plugin {
  return {
    name: 'preserve-dist-gitkeep',
    closeBundle() {
      mkdirSync(distDir, { recursive: true });
      writeFileSync(resolve(distDir, '.gitkeep'), '');
    },
  };
}

export default defineConfig({
  plugins: [react(), preserveDistGitkeep()],
  build: {
    outDir: '../internal/web/dist',
    emptyOutDir: true,
    rollupOptions: {
      output: {
        manualChunks: {
          codemirror: [
            '@codemirror/view',
            '@codemirror/state',
            '@codemirror/lang-markdown',
            '@codemirror/language',
            '@codemirror/autocomplete',
            '@codemirror/commands',
          ],
        },
      },
    },
  },
  server: {
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:7474',
        changeOrigin: true,
      },
    },
  },
});
