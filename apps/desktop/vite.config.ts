// Copyright 2024 The Kubetail Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

import babel from '@rolldown/plugin-babel';
import tailwindcss from '@tailwindcss/vite';
import react, { reactCompilerPreset } from '@vitejs/plugin-react';
import Unfonts from 'unplugin-fonts/vite';
import { defineConfig, mergeConfig } from 'vite';
import svgr from 'vite-plugin-svgr';
import { coverageConfigDefaults, defineConfig as defineVitestConfig } from 'vitest/config';

import { resolveEntityDecoderToTableBuild } from './vite/resolve-entity-decoder.ts';

// https://vite.dev/config/
const host = process.env.TAURI_DEV_HOST;
// `pnpm tauri:dev` sets the port (local-server/scripts/run-tauri-dev.go); a bare
// `pnpm tauri dev` takes tauri.conf.json's devUrl port. HMR shares it, the
// one port the dev CSP names.
const port = Number(process.env.KUBETAIL_DEV_PORT ?? 1420);

const viteConfig = (coverage: boolean) =>
  defineConfig({
    resolve: {
      tsconfigPaths: true,
    },
    plugins: [
      resolveEntityDecoderToTableBuild(),
      react(),
      !coverage &&
        babel({
          presets: [reactCompilerPreset()],
        }),
      svgr(),
      tailwindcss(),
      Unfonts({
        fontsource: {
          families: ['Roboto Flex Variable', 'Roboto Mono Variable'],
        },
      }),
    ],

    // The production CSP admits no `data:` image and no fetch to the app's own
    // origin: every asset ships as a file, and the module preload polyfill, which
    // fetches, stays out. Every engine the app runs on supports modulepreload.
    build: {
      assetsInlineLimit: 0,
      modulePreload: { polyfill: false },
    },

    // Vite options tailored for Tauri development and only applied in `tauri dev` or `tauri build`
    //
    // 1. prevent Vite from obscuring rust errors
    clearScreen: false,
    // 2. tauri expects a fixed port, fail if that port is not available
    server: {
      port,
      strictPort: true,
      host: host || '0.0.0.0',
      hmr: host ? { protocol: 'ws', host } : undefined,
      watch: {
        // 3. tell Vite to ignore watching `src-tauri`
        ignored: ['**/src-tauri/**'],
      },
    },
  });

const vitestConfig = (coverage: boolean) =>
  defineVitestConfig({
    test: {
      environment: 'jsdom',
      globals: true,
      setupFiles: ['./vitest.setup.ts'],
      // Node's own localStorage, on by default since Node 25, shadows jsdom's
      // and is undefined without --localstorage-file.
      execArgv: ['--no-experimental-webstorage'],
      // CI uploads lcov.info to Codecov, which also ignores what this excludes.
      coverage: {
        enabled: coverage,
        provider: 'v8',
        // Paths from the repo root, as Codecov and tools/coverdiff read them.
        reporter: ['text', ['lcovonly', { projectRoot: '../..' }]],
        include: ['src/**/*.{ts,tsx}', 'lint/**/*.js', 'vite/**/*.ts'],
        // Generated output, the router's wiring, the entry point, and the test
        // harness itself: a test would assert nothing the suite doesn't already.
        exclude: [
          ...coverageConfigDefaults.exclude,
          'src/gql/**',
          'src/routeTree.ts',
          'src/main.tsx',
          'src/test-utils.tsx',
        ],
      },
    },
  });

// `vitest run --mode coverage` measures coverage on the source as written. The
// React compiler strips comments inside components and hooks, `v8 ignore`
// markers included, and adds a cached branch per memoized value that only an
// unchanged re-render reaches. Every other run keeps the compiler.
export default defineVitestConfig(({ mode }) => {
  const coverage = mode === 'coverage';
  return mergeConfig(viteConfig(coverage), vitestConfig(coverage));
});
