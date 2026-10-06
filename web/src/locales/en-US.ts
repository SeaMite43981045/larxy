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
    users: 'Users',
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
      'Pick an instance on the left to see its players and settings.\nNothing is selected on a first visit; after that your last choice is remembered.',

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
      'Widest compatibility, but the backend must run online-mode=false and stops verifying accounts. larxy cannot know the real account UUID, because it never terminates encryption, so it forwards the offline UUID derived from the player name — the same one the backend would compute for itself, so what forwarding actually gains is the real client IP.',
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

    saved: 'Saved, and already in force',
    created: 'Created',
    deleted: 'Deleted',
    confirmDeleteTitle: 'Delete instance',
    confirmDeleteBody:
      'If routes still point here the delete is refused, and the refusal names them.',
    loadFailed: 'Failed to load instances',
  },
  routes: {
    title: 'Routes',
    crumb: 'hostname → instance',
    pending:
      'Not designed yet: per-route connection detail. Historical session search needs sessions to be persisted, which is M4.',
    newRoute: 'New route',
    editRoute: 'Edit route',
    hotReloadHint: 'Changes take effect immediately, with no restart.',
    hostsPlaceholder: 'mc.example.com\n*.example.com',
    hostsHint:
      'One per line. A line starting with *. is treated as a wildcard; the rest are exact hostnames.',
    targetsPlaceholder: 'Choose the instances this route may serve',
    confirmDeleteTitle: 'Delete route',
    confirmDeleteBody:
      'That hostname stops being proxied immediately, and answers with the proxy’s own MOTD.',
    created: 'Created, and already in force',
    saved: 'Saved, and already in force',
    deleted: 'Deleted, and already in force',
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
  users: {
    title: 'Users',
    crumb: 'accounts and roles',
    accounts: 'Accounts',
    roles: 'Roles',
    permissions: 'Permissions',
    newAccount: 'New account',
    newRole: 'New role',

    username: 'Username',
    password: 'Password',
    role: 'Role',
    status: 'Status',
    enabled: 'Enabled',
    disabled: 'Disabled',
    self: 'You',
    createdAt: 'Created',

    disable: 'Disable',
    enable: 'Enable',
    resetPassword: 'Reset password',
    delete: 'Delete',
    edit: 'Edit',
    save: 'Save',
    cancel: 'Cancel',
    close: 'Close',

    builtin: 'Built-in',
    allPermissions: 'Every permission (implicit)',
    allInstances: 'All instances',
    scopedTo: 'Limited to',
    userCount: '{n} account(s)',

    grantHint:
      'You can only grant permissions you hold, and only place instances from your own scope into someone else’s.',
    selfHint: 'You cannot change your own role, disable yourself, or delete yourself.',
    lastAdminHint:
      'There must always be at least one enabled administrator, or nobody could administer the panel.',
    builtinHint: 'Built-in roles cannot be deleted.',

    confirmDisableTitle: 'Disable account',
    confirmDisableBody:
      'A disabled account cannot sign in, and its existing sessions stop working immediately.',
    confirmDeleteTitle: 'Delete account',
    confirmDeleteBody:
      'This cannot be undone, and the account’s sessions are revoked with it.',
    confirmRoleDeleteTitle: 'Delete role',
    confirmRoleDeleteBody:
      'This cannot be undone. A role that accounts still hold cannot be deleted.',

    passwordFor: 'Set a new password for {name}',
    passwordPolicy: 'At least 10 characters, and not the same as the username.',
    passwordResetDone: 'Reset. That account has been signed out everywhere.',

    emptyUsers: 'There are no other accounts yet.',
    emptyRoles: 'There are no custom roles yet.',
    loadFailed: 'Failed to load accounts',
    created: 'Created',
    saved: 'Saved',
    deleted: 'Deleted',
  },
  settings: {
    title: 'Settings',
    crumb: 'panel and account',
    changePassword: 'Change password',
    changePasswordHint:
      'This revokes all of your sessions and issues a new one for this browser; other devices must sign in again.',
    currentPassword: 'Current password',
    newPassword: 'New password',
    confirmPassword: 'Confirm new password',
    submit: 'Change password',
    submitting: 'Submitting…',
    required: 'Enter your current and new password',
    tooShort: 'The new password must be at least 10 characters',
    mismatch: 'The two new passwords do not match',
    sameAsCurrent: 'The new password must differ from the current one',
    changed: 'Password changed; other devices have been signed out',
    accountInfo: 'Signed in as',
    roleIs: 'Role',
    permissionsAre: 'Permissions',
    pending: 'Not designed yet: API tokens, sampling and retention.',
  },
}

export default enUS
