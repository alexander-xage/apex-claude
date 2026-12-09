import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import { defineConfig, type Plugin } from 'vite';

const configDir = dirname(fileURLToPath(import.meta.url));

function preserveDistGitkeep(outDir: string): Plugin {
  return {
    name: 'preserve-dist-gitkeep',
    closeBundle() {
      const dir = resolve(configDir, outDir);
      mkdirSync(dir, { recursive: true });
      writeFileSync(resolve(dir, '.gitkeep'), '');
    },
  };
}

const port = Number(process.env.WAILS_VITE_PORT) || 9245;

export default defineConfig({
  plugins: [svelte(), preserveDistGitkeep('dist')],
  server: {
    port,
    strictPort: true,
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
});
