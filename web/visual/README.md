# The chart harness

The traffic chart is the one part of the panel whose failure mode is visual: an
option ECharts does not accept renders an empty box without throwing, so neither a
type check nor a build can catch it. This renders the real component against
fixture data so it can be looked at.

```sh
pnpm build:visual

# Edge and Chrome refuse to load ES modules over file:// unless this flag is given,
# and the result is a blank page without it.
msedge --headless=new --disable-gpu --allow-file-access-from-files \
  --hide-scrollbars --window-size=1000,400 --virtual-time-budget=8000 \
  --screenshot=web/visual/chart-dark.png \
  "file:///<abs path>/web/visual/dist/index.html?theme=dark"
```

`?theme=light` and `?theme=dark` pick the theme; anything else is treated as light.

What it does exercise: the real component, the real API client, the real theme
store and the real global stylesheet. Only `fetch` is stubbed, so the code path is
genuine and the data is fabricated.

What it does not: the authenticated dashboard page itself, and the layout around
the chart. Those are the panel's own plumbing and are covered by the end-to-end
suites.
