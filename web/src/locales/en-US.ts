import zhCN from './zh-CN'

// Typing the English catalogue as `typeof zhCN` turns a missing or misspelled key
// into a compile error, so the two languages cannot drift apart silently.
const enUS: typeof zhCN = {
  app: {
    name: 'larxy',
    tagline: 'Minecraft Java Edition reverse proxy',
  },
  common: {
    language: 'Language',
    loading: 'Loading…',
    refresh: 'Refresh',
    retry: 'Retry',
    yes: 'Yes',
    no: 'No',
    unknown: 'Unknown',
    none: 'None',
    edit: 'Edit',
    save: 'Save',
    cancel: 'Cancel',
    search: 'Search',
  },
  theme: {
    label: 'Theme',
    system: 'Follow system',
    light: 'Light',
    dark: 'Dark',
  },
  nav: {
    dashboard: 'Dashboard',
    instances: 'Instances',
    routes: 'Routes',
    logs: 'Logs',
    settings: 'Settings',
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
  dashboard: {
    title: 'Dashboard',
    crumb: 'live',
    onlinePlayers: 'Players online',
    activeConnections: 'Active connections',
    bytesOut: 'Outbound',
    bytesDown: 'Inbound',
    trafficPending: 'A traffic chart needs historical sampling, which arrives in M4.',
    instanceHealth: 'Instance health',
    healthUnknown: 'Not probed yet',
    healthSummary: '{healthy} / {known} up',
    routesTitle: 'Routes',
    instancesTitle: 'Instances',
    noInstances: 'No instances are configured yet.',
    noRoutes: 'No routes are configured yet.',
    loadFailed: 'Failed to load status',
  },
  instances: {
    title: 'Instances',
    crumb: 'backend Minecraft servers',
    searchPlaceholder: 'Search instances…',
    newInstance: 'New instance',

    emptyTitle: 'No instance selected',
    emptyBody:
      'Pick an instance on the left to see its players and settings. Nothing is selected on a first visit; after that your last choice is remembered.',

    players: 'Players online',
    playersCount: '{n}',
    playersEmpty: 'Nobody is playing here right now.',

    connectionParams: 'Connection',
    displayName: 'Display name',
    address: 'Address',
    weight: 'Weight',
    joinLoadBalancing: 'Joins load balancing',
    enabled: 'Enabled',

    forwarding: 'Real IP forwarding',
    forwardingNone: 'Not forwarded',
    forwardingNoneHint:
      'The backend sees the proxy address, so its bans, allowlists and logs are wrong',
    forwardingProxyV2: 'PROXY protocol v2',
    forwardingProxyV2Hint:
      'Recommended. Native on Paper, but Fabric and Forge need a mod',
    forwardingBungee: 'BungeeCord legacy injection',
    forwardingBungeeHint:
      'Widest compatibility, but the backend must run online-mode=false and stops verifying accounts',
    forwardingHintProxyV2:
      'Set proxies.proxy-protocol: true in config/paper-global.yml. Once enabled, direct connections to this backend fail — the client sends no PROXY header and the decoder drops the connection — so firewall the port to the proxy address only, or anyone can forge a source IP.',
    forwardingHintBungee:
      'Set settings.bungeecord: true in spigot.yml and online-mode=false in server.properties, usually with enforce-secure-profile=false as well. The backend stops verifying accounts.',
    forwardingHintNone:
      'With forwarding off, the backend records the proxy address in its logs, bans and allowlists. For a proxy and backend on the same machine, that is often acceptable.',

    motdMaintenance: 'MOTD and maintenance',
    maintenanceMode: 'Maintenance mode: refuse new connections, still visible in the server list',
    maintenanceMOTD: 'Maintenance message',
    motdOverride: 'MOTD override',
    motdOverridePlaceholder: 'Leave empty to pass the backend its own MOTD',

    usedByRoutes: 'Used by {n} route(s)',
    backendVersion: 'Backend version',
    backendMOTD: 'Backend MOTD',
    backendPlayers: 'Backend players',
    latency: 'Latency',
    healthKnown: 'Up',
    healthDown: 'Unreachable',
    healthUnknown: 'Not probed yet',
    lastChecked: 'Last probed',

    colPlayer: 'Player',
    colClientIp: 'Source IP',
    colProtocol: 'Protocol',
    colDuration: 'Duration',
    colUp: 'Up',
    colDown: 'Down',

    readOnlyNote: 'Read-only for now: the write API and hot reload are the next step.',
    loadFailed: 'Failed to load instances',
  },
  routes: {
    title: 'Routes',
    crumb: 'hostname → instance',
    pending:
      'Not designed yet: editing hostnames and wildcards, and per-route connection detail. Historical session search needs sessions to be persisted, which is M4.',
    colName: 'Name',
    colHosts: 'Hostnames',
    colInstances: 'Instances',
    colPlayers: 'Online',
    colEnabled: 'Usable',
  },
  logs: {
    title: 'Logs',
    crumb: '',
    pending: 'Not designed yet: filtering, searching and inspecting connection and system logs.',
  },
  settings: {
    title: 'Settings',
    crumb: '',
    pending:
      'Not designed yet: administrator password, API tokens, language and theme, sampling and retention.',
  },
}

export default enUS
