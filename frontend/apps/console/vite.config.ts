// defineConfig from vitest/config (a superset of vite's) so the `test` block
// below is typed; it is otherwise the same config Vite consumes for the build.
import { defineConfig } from 'vitest/config';
import { loadEnv, searchForWorkspaceRoot } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';
import path from 'path';
import { transformAsync } from '@babel/core';
import { babelOptimizerPlugin } from '@graphql-codegen/client-preset';
import { readerFrameHeaders } from './frame-headers';

// The frontend talks to the DeviceChain services over GraphQL. Each functional
// area serves its own /graphql endpoint; the cluster ingress (deploy/helm
// ingress) exposes them at https://<host>/api/<area>/graphql and strips the
// /api/<area> prefix before the request reaches the service, while serving the
// built SPA at "/".
//
// In dev we mirror that contract: the GraphQL client builds URLs as
// `/api/<area>/graphql`, and this proxy forwards `/api/<area>/...` to a backend,
// stripping the `/api/<area>` prefix so a single locally-run service (which
// serves plain `/graphql`) answers. To exercise full multi-service routing,
// point VITE_GATEWAY_TARGET at a real instance's ingress and drop the rewrite
// below (the ingress speaks the same `/api/<area>` contract, so the path passes
// through unchanged).
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), '');
  return {
    // Codegen's optimizer turns graphql(`...`) into direct document imports, so
    // production can discard the generated lookup maps and duplicate query text.
    plugins: [react(), tailwindcss(), readerFrameHeaders, {
      name: 'graphql-document-imports',
      apply: 'build',
      enforce: 'pre',
      async transform(source, id) {
        if (!/\/src\/lib\/api\/[^/]+\.ts$/.test(id.replace(/\\/g, '/'))) return;
        const area = /import\s*\{\s*graphql\s*\}\s*from\s*['"]@\/gql\/([^'"]+)['"]/.exec(source)?.[1];
        if (!area) return;
        const result = await transformAsync(source, {
          filename: id,
          babelrc: false,
          configFile: false,
          parserOpts: { plugins: ['typescript'] },
          plugins: [[babelOptimizerPlugin, {
            artifactDirectory: path.resolve(__dirname, 'src/gql', area),
            gqlTagName: 'graphql',
          }]],
          sourceMaps: true,
        });
        if (!result?.code) throw new Error(`GraphQL document optimization failed: ${id}`);
        return { code: result.code, map: result.map };
      },
    }],
    build: {
      // Hashed build output lives under /_app/, NOT Vite's default /assets/: the console has a
      // client-side route at /assets/<token> (the asset registry), and a static directory of the
      // same name makes nginx answer a refresh or shared link with the immutable-cache 404 block.
      // Keep this in step with the `location /_app/` block in deploy/nginx.conf.
      assetsDir: '_app',
      // The building file reader stays in files of its own, however small: inlined, it would be
      // downloaded with the page that offers the import, before anyone chooses a file.
      assetsInlineLimit: (file) => (/[\\/]routes[\\/]buildings[\\/]ifc[\\/]/.test(file) ? false : undefined),
      // The shared components the pages use. Left to itself the bundler writes each one the first
      // download does not hold as a file of its own, and each compresses alone: about 20 kB of the
      // total budget. `start` claims the first download's modules first, so `parts` cannot pull a
      // lazy one into it.
      rolldownOptions: {
        output: {
          codeSplitting: {
            groups: [
              { name: 'start', tags: ['$initial'], priority: 2 },
              { name: 'parts', test: /src[\\/]components[\\/]/, minShareCount: 3, priority: 1 },
            ],
          },
        },
      },
    },
    // The console is a browser app, so its unit tests default to a DOM
    // environment: anything touching window/localStorage (the i18n config and
    // its browser language detector, ADR-066) needs it, and a per-file
    // `@vitest-environment` docblock proved unreliable across Node versions in
    // CI. Pure-logic tests run fine here too (jsdom is a superset). jsdom is a
    // devDependency of this workspace.
    test: {
      environment: 'jsdom',
      // Force a working in-memory localStorage — newer Node's experimental
      // native global shadows jsdom's and is unavailable without a flag (see the
      // setup file). Runs after the environment is set up, before test files.
      setupFiles: ['./vitest.setup.ts'],
    },
    resolve: {
      alias: {
        '@': path.resolve(__dirname, './src'),
      },
    },
    server: {
      port: 5173,
      fs: {
        // The area-catalog test reads the Helm chart's own `$known` list to check
        // the client's Area vocabulary against the areas the chart can actually
        // deploy, rather than keeping a third copy of that list here for the two
        // to drift away from. The chart sits above the npm workspace root, which
        // Vite denies by default, so it needs an explicit entry.
        //
        // 🔴 searchForWorkspaceRoot is not decoration. Setting `fs.allow` at all
        // REPLACES Vite's automatic workspace-root allowance, so a hand-written
        // list silently revokes access to frontend/packages/* — every page
        // importing @devicechain/{client,dashboards,widgets} then 403s in
        // `npm run dev`. Measured: with allow: ['..', <helm>], a request for
        // /@fs/.../packages/client/src/index.ts returned 403 while the chart
        // returned 200.
        //
        // 🔴 AND IT GOVERNS VITEST TOO, not only the dev server — this comment
        // used to say otherwise and was measured to be wrong. A test importing a
        // path outside the allow list fails with `Error: Denied ID …`, which is
        // how the two backend entries below came to be needed at all.
        //
        // Each entry is the NARROWEST directory that is actually imported, for
        // the same reason the chart entry names deploy/helm rather than deploy:
        // the dev server serves anything reachable under an allowed root via
        // /@fs/, so a whole-tree grant would also serve every untracked local
        // file a developer happens to leave there.
        allow: [
          searchForWorkspaceRoot(process.cwd()),
          path.resolve(__dirname, '../../../deploy/helm'),
          // The rule taxonomy + compiler dispatch (taxonomy-lockstep.test.ts).
          path.resolve(__dirname, '../../../backend/services/event-processing/internal/rules'),
          // The CEL predicate environment (cel-vocabulary.test.ts).
          path.resolve(__dirname, '../../../backend/services/event-processing/internal/detect/predicate'),
          // The connector-action timeout ceiling (taxonomy-lockstep.test.ts).
          path.resolve(__dirname, '../../../backend/services/event-processing/connectorwire'),
          // The served update-management schema (api/update-management.test.ts), checked
          // against the operations the console documents cover.
          path.resolve(__dirname, '../../../backend/services/update-management/graphql'),
        ],
      },
      proxy: {
        '/api/integrations': {
          target: env.VITE_INTEGRATIONS_TARGET || env.VITE_GATEWAY_TARGET || 'http://localhost:8080',
          changeOrigin: true,
          rewrite: (p) => p.replace(/^\/api\/integrations/, '/integrations'),
        },
        '/api': {
          target: env.VITE_GATEWAY_TARGET || 'http://localhost:8080',
          changeOrigin: true,
          rewrite: (p) => p.replace(/^\/api\/[^/]+/, ''),
        },
      },
    },
  };
});
