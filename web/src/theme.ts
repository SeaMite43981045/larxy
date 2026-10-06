import { computed, ref, watchEffect } from 'vue'
import { defineStore } from 'pinia'
import type { GlobalThemeOverrides } from 'naive-ui'

export type ThemeMode = 'system' | 'light' | 'dark'

const STORAGE_KEY = 'larxy.theme'
const MODES: ThemeMode[] = ['system', 'light', 'dark']

/**
 * Theme state for the panel.
 *
 * The mode is a preference and lives in localStorage rather than the database,
 * for the same reason the last-viewed instance does: it describes this browser,
 * not the deployment. `isDark` is what the UI reads, so the system setting is
 * resolved in one place instead of being re-derived in every component.
 */
export const useThemeStore = defineStore('theme', () => {
  const saved = localStorage.getItem(STORAGE_KEY)
  const mode = ref<ThemeMode>(MODES.includes(saved as ThemeMode) ? (saved as ThemeMode) : 'system')

  const media = window.matchMedia('(prefers-color-scheme: dark)')
  const systemDark = ref(media.matches)
  media.addEventListener('change', (event) => {
    systemDark.value = event.matches
  })

  const isDark = computed(
    () => mode.value === 'dark' || (mode.value === 'system' && systemDark.value),
  )

  watchEffect(() => {
    // data-theme drives the CSS custom properties; color-scheme makes form
    // controls and scrollbars follow, which otherwise stay light in dark mode.
    document.documentElement.dataset.theme = isDark.value ? 'dark' : 'light'
    document.documentElement.style.colorScheme = isDark.value ? 'dark' : 'light'
  })

  function setMode(next: ThemeMode): void {
    mode.value = next
    localStorage.setItem(STORAGE_KEY, next)
  }

  function cycle(): void {
    setMode(MODES[(MODES.indexOf(mode.value) + 1) % MODES.length])
  }

  return { mode, isDark, setMode, cycle }
})

/**
 * The accent colour, in two tiers.
 *
 * #00b585 reaches only 2.42:1 against white, so it cannot carry text and it
 * cannot be filled with white text either. Fills and graphics use it with dark
 * text on top; anything read as text uses the darker variant. This mirrors what
 * docs/UI.md records, and is measured rather than chosen by eye.
 */
export const ACCENT = {
  light: {
    accent: '#00b585',
    accentText: '#00795a',
    accentHover: '#00a077',
    accentPressed: '#008a67',
    onAccent: '#04120d',
  },
  dark: {
    accent: '#2ed3a3',
    accentText: '#2ed3a3',
    accentHover: '#4bdcb1',
    accentPressed: '#17c294',
    onAccent: '#04120d',
  },
} as const

/**
 * naive-ui theme overrides.
 *
 * Geometry is set here rather than in CSS so that every naive-ui component —
 * including ones added later — picks up the 2px radius and the panel's own type
 * scale without per-component styles.
 */
export function themeOverrides(dark: boolean): GlobalThemeOverrides {
  const a = dark ? ACCENT.dark : ACCENT.light
  return {
    common: {
      primaryColor: a.accent,
      primaryColorHover: a.accentHover,
      primaryColorPressed: a.accentPressed,
      primaryColorSuppl: a.accentHover,
      borderRadius: '2px',
      borderRadiusSmall: '2px',
      fontSize: '13px',
      fontFamily:
        'system-ui, -apple-system, "Segoe UI", Roboto, "Noto Sans SC", "Microsoft YaHei", sans-serif',
      fontFamilyMono:
        'ui-monospace, SFMono-Regular, "SF Mono", Menlo, Consolas, "Liberation Mono", monospace',
    },
  }
}
