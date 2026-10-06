import zhCN from './zh-CN'

// Typing the English catalogue as `typeof zhCN` turns a missing or misspelled
// key into a compile error, so the two languages cannot drift apart silently.
const enUS: typeof zhCN = {
  app: {
    name: 'larxy',
    tagline: 'Minecraft Java Edition reverse proxy',
  },
  common: {
    language: 'Language',
    loading: 'Loading…',
    refresh: 'Refresh',
    unknown: 'Unknown',
    yes: 'Yes',
    no: 'No',
  },
  auth: {
    signInTitle: 'Sign in',
    signInSubtitle: 'Use the panel administrator account',
    username: 'Username',
    password: 'Password',
    usernamePlaceholder: 'Enter your username',
    passwordPlaceholder: 'Enter your password',
    submit: 'Sign in',
    submitting: 'Signing in…',
    signOut: 'Sign out',
    required: 'Enter both a username and a password',
    failed: 'Sign-in failed',
  },
  nav: {
    dashboard: 'Dashboard',
  },
  dashboard: {
    title: 'Dashboard',
    controlPlane: 'Control plane status',
    uptime: 'Uptime',
    version: 'Version',
    commit: 'Commit',
    runtime: 'Runtime',
    platform: 'Platform',
    panelBind: 'Panel listening on',
    scheme: 'Request scheme',
    clientIp: 'Your source IP',
    behindProxy: 'Via trusted reverse proxy',
    databasePath: 'Database',
    dashboardBuilt: 'Dashboard built',
    dataPlane: 'Data plane',
    dataPlaneEnabled: 'Enabled',
    dataPlaneDisabled: 'Not enabled',
    dataPlaneOffTitle: 'The data plane is not enabled',
    dataPlaneOffBody: 'This build serves the control plane only, with no Minecraft listener.',
    dataPlaneOnTitle: 'Hostname routing is live',
    dataPlaneOnBody:
      'Backend pools, player listings, live statistics and real-IP forwarding arrive in M2–M4.',
    listeners: 'Listening on',
    activeConnections: 'Active connections',
    routes: 'Routes',
    placeholderTitle: 'The embedded dashboard is a placeholder',
    placeholderBody:
      'Run pnpm install && pnpm build inside web/, then rebuild, to get the real panel.',
    loadFailed: 'Failed to load status',
  },
}

export default enUS
