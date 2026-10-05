import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import Components from 'unplugin-vue-components/vite'
import { NaiveUiResolver } from 'unplugin-vue-components/resolvers'

// The build output goes straight into the Go package that embeds it, so a single
// `go build` yields a binary that already contains the dashboard.
//
// naive-ui is imported on demand through NaiveUiResolver: it is CSS-in-JS and
// declares no stylesheets to include, so nothing else is needed for styling.
export default defineConfig({
  plugins: [
    vue(),
    Components({
      resolvers: [NaiveUiResolver()],
      dts: 'src/components.d.ts',
    }),
  ],
  build: {
    outDir: '../internal/web/dist',
    // The output directory is outside the Vite root, so emptying it must be
    // requested explicitly. scripts/postbuild.mjs restores the .gitkeep that
    // keeps the directory present in version control.
    emptyOutDir: true,
  },
  server: {
    // `pnpm dev` serves the dashboard with hot reload and forwards API calls to
    // a locally running larxy, so the panel can be developed without rebuilding
    // the Go binary.
    proxy: {
      '/api': 'http://127.0.0.1:23065',
    },
  },
})
