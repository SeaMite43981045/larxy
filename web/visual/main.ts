// A harness that renders the real traffic chart against fixture data.
//
// It exists because the chart is the one part of the panel whose failure mode is
// visual: an option ECharts does not accept renders an empty box without throwing,
// which no type check or build can catch. Opened over file:// so no server is needed.
//
// What it does not do is exercise the panel's own plumbing. It renders the real
// component, through the real API client, with `fetch` stubbed — so the component's
// code path is genuine and only the data is fabricated.

import { createApp, h } from 'vue'
import { createPinia } from 'pinia'
import { NConfigProvider, NMessageProvider } from 'naive-ui'

import { i18n } from '../src/i18n'
import { useThemeStore, themeOverrides } from '../src/theme'
import TrafficChart from '../src/components/TrafficChart.vue'
// The panel's global stylesheet, which is where the card and grid classes live. Without
// it the chart mounts into a container with no width and draws a hundred pixels wide.
import '../src/styles.css'

// Ten-second samples across a few hours, with a plausible shape: players rise, peak,
// and fall, and a burst of errors lands in the middle.
const START = Date.now() - 3 * 60 * 60 * 1000
const STEP = 10_000

function sample(index: number, route: string, instance: string, scale: number) {
  const at = new Date(START + index * STEP).toISOString()
  // A smooth rise and fall so the line has a readable shape rather than noise.
  const phase = (index % 1080) / 1080
  const shape = Math.sin(phase * Math.PI)
  const online = Math.round(shape * 14 * scale)
  const connections = index % 6 === 0 ? Math.round(shape * 2 * scale) : 0
  // One window where things go wrong, so the error series is visible.
  const errors = index > 600 && index < 660 ? 2 : 0
  return {
    at,
    route,
    instance,
    connections,
    online,
    players: online,
    bytes_up: online * 512,
    bytes_down: online * 4096,
    pings: index % 3 === 0 ? 1 : 0,
    errors,
  }
}

const samples = []
for (let i = 0; i < 1080; i++) {
  samples.push(sample(i, 'survival', 'survival-1', 1))
  samples.push(sample(i, 'creative', 'creative-1', 0.4))
}

const payload = {
  samples,
  granularity: 'raw',
  since: new Date(START).toISOString(),
  until: new Date().toISOString(),
}

// Stubbed before the component mounts, so its first load gets the fixture.
globalThis.fetch = async (input: RequestInfo | URL) => {
  const url = typeof input === 'string' ? input : input.toString()
  if (url.includes('/api/metrics')) {
    return new Response(JSON.stringify(payload), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    })
  }
  return new Response(JSON.stringify({ error: 'the harness only serves metrics' }), {
    status: 404,
    headers: { 'Content-Type': 'application/json' },
  })
}

const params = new URLSearchParams(location.search)
const wanted = params.get('theme') === 'dark' ? 'dark' : 'light'
// The fixture range, so a long window can be rendered as well.
const range = params.get('range')
if (range) {
  ;(payload as { granularity: string }).granularity = range === '30d' ? 'hourly' : 'raw'
}

const Root = {
  setup() {
    const theme = useThemeStore()
    theme.setMode(wanted)
    return () =>
      h(
        NConfigProvider,
        { themeOverrides: themeOverrides(theme.isDark) },
        { default: () => h(NMessageProvider, null, { default: () => h(TrafficChart) }) },
      )
  },
}

createApp(Root).use(createPinia()).use(i18n).mount('#app')
