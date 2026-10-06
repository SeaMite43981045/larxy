import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import Components from 'unplugin-vue-components/vite'
import { NaiveUiResolver } from 'unplugin-vue-components/resolvers'

// Builds the chart harness into a self-contained page that opens over file://.
//
// It is a separate config from the panel's because the two have different entries and
// different output directories, and because the harness must not end up in the
// embedded bundle: it is a way to look at a component, not part of the product.
//
//   pnpm exec vite build --config vite.visual.config.ts
//   msedge --headless --screenshot=shot.png "file:///.../visual/dist/index.html?theme=dark"
export default defineConfig({
  root: 'visual',
  // Relative asset paths, because the page is opened from the filesystem rather than
  // served from a root.
  base: './',
  plugins: [
    vue(),
    Components({
      resolvers: [NaiveUiResolver()],
      dts: false,
    }),
  ],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
})
