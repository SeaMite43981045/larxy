<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { NButton, NSpin } from 'naive-ui'
import * as echarts from 'echarts/core'
import { BarChart, LineChart } from 'echarts/charts'
import { GridComponent, LegendComponent, TooltipComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'

import { fetchMetrics, type MetricSample } from '../api/client'
import { useThemeStore } from '../theme'

// Only the pieces this chart uses, so the bundle does not carry all of ECharts.
echarts.use([BarChart, LineChart, GridComponent, LegendComponent, TooltipComponent, CanvasRenderer])

const { t } = useI18n()
const theme = useThemeStore()

/** The windows the API accepts. */
const RANGES = ['1h', '6h', '24h', '7d', '30d'] as const
type Range = (typeof RANGES)[number]

const range = ref<Range>('1h')
const samples = ref<MetricSample[]>([])
const granularity = ref('raw')
const loading = ref(false)
const errorMessage = ref('')

// shallowRef, because ECharts instances must not be made reactive: a proxy around
// one breaks its internal identity checks and the chart stops responding.
const container = ref<HTMLDivElement | null>(null)
const chart = shallowRef<echarts.ECharts | null>(null)

/**
 * Folds the per-route samples into one series per timestamp.
 *
 * The API returns a row per route and instance, which is what a future per-route
 * chart needs. This view is about the proxy as a whole, so the rows are combined —
 * and the combination differs by field: a concurrent count is added across
 * instances because two instances really do have two players, while a rate is added
 * because two intervals really did see that many connections.
 */
const series = computed(() => {
  const byTime = new Map<number, { players: number; connections: number; pings: number; errors: number }>()
  for (const sample of samples.value) {
    const at = Date.parse(sample.at)
    if (Number.isNaN(at)) continue
    const bucket = byTime.get(at) ?? { players: 0, connections: 0, pings: 0, errors: 0 }
    bucket.players += sample.players
    bucket.connections += sample.connections
    bucket.pings += sample.pings
    bucket.errors += sample.errors
    byTime.set(at, bucket)
  }
  return [...byTime.entries()].sort((a, b) => a[0] - b[0])
})

const hasData = computed(() => series.value.length > 0)

async function load(): Promise<void> {
  loading.value = true
  try {
    const payload = await fetchMetrics({ range: range.value })
    samples.value = payload.samples
    granularity.value = payload.granularity
    errorMessage.value = ''
  } catch (error) {
    errorMessage.value = error instanceof Error ? error.message : String(error)
  } finally {
    loading.value = false
  }
}

/** Builds the option from the current theme, so a theme change can rebuild it. */
function buildOption(): echarts.EChartsCoreOption {
  const dark = theme.isDark
  const axis = dark ? 'rgba(255,255,255,0.28)' : 'rgba(0,0,0,0.22)'
  const label = dark ? 'rgba(255,255,255,0.55)' : 'rgba(0,0,0,0.48)'
  const split = dark ? 'rgba(255,255,255,0.07)' : 'rgba(0,0,0,0.06)'
  const accent = '#00b585'
  const danger = dark ? '#e88080' : '#d03050'

  const times = series.value.map(([at]) => new Date(at))
  const players = series.value.map(([, v]) => v.players)
  const connections = series.value.map(([, v]) => v.connections)
  const errors = series.value.map(([, v]) => v.errors)

  return {
    grid: { left: 8, right: 8, top: 34, bottom: 4, containLabel: true },
    tooltip: {
      trigger: 'axis',
      // The chart is dense at long ranges, so a crosshair that snaps to the nearest
      // point is more usable than one that follows the pointer exactly.
      axisPointer: { type: 'line' },
    },
    legend: {
      top: 0,
      right: 0,
      icon: 'roundRect',
      itemWidth: 8,
      itemHeight: 8,
      textStyle: { color: label, fontSize: 11 },
      data: [
        t('dashboard.chartPlayers'),
        t('dashboard.chartConnections'),
        t('dashboard.chartErrors'),
      ],
    },
    xAxis: {
      type: 'time',
      axisLine: { lineStyle: { color: axis } },
      axisLabel: { color: label, fontSize: 11, hideOverlap: true },
      splitLine: { show: false },
    },
    yAxis: {
      type: 'value',
      minInterval: 1,
      axisLine: { show: false },
      axisLabel: { color: label, fontSize: 11 },
      splitLine: { lineStyle: { color: split } },
    },
    series: [
      {
        name: t('dashboard.chartErrors'),
        type: 'line',
        data: times.map((time, i) => [time, errors[i]]),
        showSymbol: false,
        lineStyle: { width: 1.5, color: danger },
        itemStyle: { color: danger },
        // Drawn under the others: an error is worth seeing but should not be the
        // loudest thing on a healthy chart.
        z: 1,
      },
      {
        name: t('dashboard.chartConnections'),
        type: 'bar',
        data: times.map((time, i) => [time, connections[i]]),
        itemStyle: { color: dark ? 'rgba(255,255,255,0.16)' : 'rgba(0,0,0,0.14)' },
        barMaxWidth: 10,
        z: 2,
      },
      {
        name: t('dashboard.chartPlayers'),
        type: 'line',
        data: times.map((time, i) => [time, players[i]]),
        showSymbol: false,
        smooth: false,
        lineStyle: { width: 2, color: accent },
        itemStyle: { color: accent },
        areaStyle: { color: accent, opacity: dark ? 0.16 : 0.1 },
        z: 3,
      },
    ],
    animation: false,
  }
}

function render(): void {
  if (!container.value) return
  if (!chart.value) {
    chart.value = echarts.init(container.value)
  }
  // notMerge, because a shorter series list would otherwise leave the previous
  // series' settings behind.
  chart.value.setOption(buildOption(), true)
}

function resize(): void {
  chart.value?.resize()
}

onMounted(() => {
  void load().then(render)
  window.addEventListener('resize', resize)
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', resize)
  chart.value?.dispose()
  chart.value = null
})

// Redraw when the data arrives.
watch(series, () => render())

// And when the theme changes, which changes every colour in the option.
watch(
  () => theme.isDark,
  () => render(),
)

watch(range, async () => {
  await load()
  render()
})
</script>

<template>
  <div class="card">
    <header>
      <b>{{ t('dashboard.chartTitle') }}</b>
      <span class="faint" style="font-size: 11px">
        {{ granularity === 'hourly' ? t('dashboard.chartHourly') : t('dashboard.chartRaw') }}
      </span>
      <span class="spacer" />
      <div class="ranges">
        <n-button
          v-for="option in RANGES"
          :key="option"
          size="tiny"
          :quaternary="range !== option"
          :secondary="range === option"
          @click="range = option"
        >
          {{ option }}
        </n-button>
      </div>
    </header>

    <div v-if="errorMessage" class="muted" style="padding: 12px">
      {{ t('dashboard.loadFailed') }}: {{ errorMessage }}
    </div>
    <div v-else-if="!hasData && !loading" class="muted" style="padding: 12px">
      {{ t('dashboard.chartEmpty') }}
    </div>
    <div v-show="hasData" ref="container" class="chart" />
    <div v-if="loading" class="muted" style="padding: 8px">
      <n-spin size="small" />
    </div>
  </div>
</template>

<style scoped>
header {
  display: flex;
  align-items: center;
  gap: 10px;
}

.spacer {
  flex: 1;
}

.ranges {
  display: flex;
  gap: 2px;
}

.chart {
  width: 100%;
  height: 220px;
}
</style>
