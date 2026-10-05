// `vite build` empties internal/web/dist because it is outside the Vite root,
// which also removes the .gitkeep that keeps the directory in version control.
// Recreating it here keeps the working tree clean after every build.
import { mkdirSync, writeFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const dist = resolve(here, '..', '..', 'internal', 'web', 'dist')

mkdirSync(dist, { recursive: true })
writeFileSync(
  resolve(dist, '.gitkeep'),
  '# Keeps internal/web/dist present so that //go:embed all:dist resolves on a\n' +
    '# fresh clone, before the dashboard has been built.\n',
)

console.log(`postbuild: ensured ${dist}`)
