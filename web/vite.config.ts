import { svelte } from '@sveltejs/vite-plugin-svelte';
import { defineConfig } from 'vitest/config';

export default defineConfig({
  base: './',
  plugins: [svelte()],
  // Every browser the target names knows modulepreload, and data: images are against wardend's CSP.
  build: { modulePreload: { polyfill: false }, assetsInlineLimit: 0 },
  test: { include: ['src/**/*.test.ts'] },
  resolve: process.env.VITEST ? { conditions: ['browser'] } : undefined, // else Svelte's runes don't react
  // `npm run dev` shows the page as you edit it, with the data of a warden-demo running next to it.
  server: { proxy: { '/api': 'http://127.0.0.1:8080' } },
});
