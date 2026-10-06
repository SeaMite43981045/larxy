/** Typed client for the larxy panel API. */

export interface User {
  id: number
  username: string
  role: string
  /**
   * What this account may do. Carried so the panel can hide pages that would
   * refuse the account anyway — a convenience, not a security boundary: every
   * endpoint checks again on the server.
   */
  permissions: string[]
  all_instances: boolean
  instances: string[]
}

/** A panel account, as the user management page sees it. */
export interface UserAccount {
  id: number
  username: string
  role: string
  disabled: boolean
  /** True for the signed-in account, which the UI must not let you modify. */
  is_self: boolean
  created_at: string
}

export interface RoleView {
  name: string
  builtin: boolean
  /** Holds every permission implicitly, including ones added in later releases. */
  all_permissions: boolean
  all_instances: boolean
  instances: string[]
  permissions: string[]
  /** What the role actually confers; for an all-permissions role, everything. */
  effective_permissions: string[]
  user_count: number
}

/** The permission vocabulary, in the order the panel presents it. */
export const ALL_PERMISSIONS = [
  'dashboard.view',
  'instances.view',
  'instances.write',
  'routes.view',
  'routes.write',
  'logs.view',
  'users.view',
  'users.write',
] as const

export interface LoginResponse {
  user: User
  expires_at: string
}

/** Live figures attached to an instance or a route. */
export interface Counters {
  connections: number
  players: number
  bytes_up: number
  bytes_down: number
}

/**
 * An instance's last health probe.
 *
 * `known` is separate from `healthy` on purpose: before the first probe finishes
 * there is no answer, and treating "unchecked" as "healthy" is how a dead backend
 * looks fine.
 */
export interface HealthView {
  known: boolean
  healthy: boolean
  latency_ms?: number
  error?: string
  checked_at?: string
  backend_version?: string
  backend_protocol?: number
  backend_motd?: string
  backend_players?: number
  backend_max_players?: number
}

export interface InstanceView extends Counters {
  name: string
  address: string
  enabled: boolean
  weight: number
  forwarding: string
  maintenance: boolean
  maintenance_motd: string
  motd_override: string
  routes: string[]
  health: HealthView
}

/**
 * A route's own access rules.
 *
 * The allow list wins over the deny list, so an entry on both is allowed. The
 * route layer only narrows the global one: both have to admit a connection.
 */
export interface RouteAccess {
  allow_ips: string[]
  deny_ips: string[]
  allow_names: string[]
  deny_names: string[]
}

export interface RouteView extends Counters {
  name: string
  hosts: string[]
  wildcards: string[]
  instances: string[]
  lb: string
  access: RouteAccess
  enabled_instances: number
}

/** One in-flight connection. */
export interface LiveSession {
  id: string
  client_addr: string
  host: string
  raw_host: string
  route: string
  instance: string
  backend: string
  player_name: string
  protocol: number
  intent: number
  started_at: string
  duration_seconds: number
  bytes_up: number
  bytes_down: number
}

export interface Overview extends Counters {
  version: string
  uptime_seconds: number
  listeners: string[]
  instances: number
  routes: number
  instances_known: number
  instances_healthy: number
}

export interface DataPlaneStatus {
  enabled: boolean
  listeners: string[]
  active_connections: number
  routes: number
}

export interface StatusResponse {
  version: string
  commit: string
  go_version: string
  os: string
  arch: string
  started_at: string
  uptime_seconds: number
  panel: {
    bind: string
    scheme: string
    client_ip: string
    behind_trusted_proxy: boolean
  }
  database: { path: string }
  dashboard_built: boolean
  data_plane: DataPlaneStatus
}

/** ApiError carries the HTTP status so callers can distinguish 401 from a fault. */
export class ApiError extends Error {
  readonly status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers)
  if (init.body !== undefined && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }

  const res = await fetch(path, {
    ...init,
    headers,
    // The session cookie is HttpOnly, so it can only travel via the browser.
    credentials: 'same-origin',
    // Authentication state must never come from a cached response.
    cache: 'no-store',
  })

  if (res.status === 204) {
    return undefined as T
  }

  const text = await res.text()
  let payload: unknown
  if (text) {
    try {
      payload = JSON.parse(text)
    } catch {
      throw new ApiError(res.status, `malformed response from server (HTTP ${res.status})`)
    }
  }

  if (!res.ok) {
    throw new ApiError(res.status, extractError(payload, res.status))
  }

  return payload as T
}

function extractError(payload: unknown, status: number): string {
  if (payload && typeof payload === 'object' && 'error' in payload) {
    const value = (payload as { error: unknown }).error
    if (typeof value === 'string' && value !== '') {
      return value
    }
  }
  return `HTTP ${status}`
}

export const health = (): Promise<{ status: string; version: string; uptime_seconds: number }> =>
  request('/api/health')

export const signIn = async (username: string, password: string): Promise<User> => {
  const res = await request<LoginResponse>('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({ username, password }),
  })
  return res.user
}

export const signOut = (): Promise<void> => request('/api/auth/logout', { method: 'POST' })

export const me = (): Promise<User> => request('/api/auth/me')

export const fetchStatus = (): Promise<StatusResponse> => request('/api/status')

export const fetchOverview = (): Promise<Overview> => request('/api/overview')

export const fetchInstances = async (): Promise<InstanceView[]> => {
  const res = await request<{ instances: InstanceView[] }>('/api/instances')
  return res.instances ?? []
}

export const fetchInstance = (name: string) =>
  request<{ instance: InstanceView; players: LiveSession[] }>(
    `/api/instances/${encodeURIComponent(name)}`,
  )

export const fetchRoutes = async (): Promise<RouteView[]> => {
  const res = await request<{ routes: RouteView[] }>('/api/routes')
  return res.routes ?? []
}

export const fetchSessions = async (): Promise<LiveSession[]> => {
  const res = await request<{ sessions: LiveSession[] }>('/api/sessions')
  return res.sessions ?? []
}

// ---- configuration writes ---------------------------------------------------

export interface InstanceWrite {
  name?: string
  address?: string
  enabled?: boolean
  weight?: number
  forwarding?: string
  maintenance?: boolean
  maintenance_motd?: string
  motd_override?: string
}

/**
 * Creates an instance.
 *
 * The server requires an unrestricted instances.write permission: an instance
 * created by a scoped account would fall outside that account's own scope.
 */
export const createInstance = (body: InstanceWrite): Promise<{ instances: InstanceView[] }> =>
  request('/api/instances', { method: 'POST', body: JSON.stringify(body) })

/**
 * Updates an instance. The body is a partial update: omitted fields keep their
 * current values, so a switch can be flipped without resending everything.
 */
export const updateInstance = (
  name: string,
  body: InstanceWrite,
): Promise<{ instances: InstanceView[] }> =>
  request(`/api/instances/${encodeURIComponent(name)}`, {
    method: 'PUT',
    body: JSON.stringify(body),
  })

export const deleteInstance = (name: string): Promise<{ instances: InstanceView[] }> =>
  request(`/api/instances/${encodeURIComponent(name)}`, { method: 'DELETE' })

export interface RouteWrite {
  name?: string
  hosts?: string[]
  wildcards?: string[]
  instances?: string[]
  lb?: string
  /**
   * A list that is omitted keeps whatever is stored; an empty list clears it.
   * That is what makes emptying a rule the way to remove one.
   */
  access?: Partial<RouteAccess>
}

export const createRoute = (body: RouteWrite): Promise<{ routes: RouteView[] }> =>
  request('/api/routes', { method: 'POST', body: JSON.stringify(body) })

export const updateRoute = (name: string, body: RouteWrite): Promise<{ routes: RouteView[] }> =>
  request(`/api/routes/${encodeURIComponent(name)}`, {
    method: 'PUT',
    body: JSON.stringify(body),
  })

export const deleteRoute = (name: string): Promise<{ routes: RouteView[] }> =>
  request(`/api/routes/${encodeURIComponent(name)}`, { method: 'DELETE' })

// ---- the configuration self-check -------------------------------------------

/** One thing the self-check wants the operator to know about. */
export interface Finding {
  severity: 'error' | 'warning' | 'info'
  /** A stable identifier, so the panel can key on it rather than on the prose. */
  code: string
  message: string
  advice?: string
  route?: string
  instance?: string
}

export interface DiagnosticsPayload {
  findings: Finding[]
  checked_at: string
}

export const fetchDiagnostics = (): Promise<DiagnosticsPayload> =>
  request('/api/diagnostics')

// ---- sampled history --------------------------------------------------------

/**
 * One interval of counters for a route and instance.
 *
 * `online` and `players` are the state at the end of the interval; the rest are
 * sums over it. A caller has to know that difference before adding them up.
 */
export interface MetricSample {
  at: string
  route: string
  instance: string
  connections: number
  online: number
  players: number
  bytes_up: number
  bytes_down: number
  pings: number
  errors: number
}

export interface MetricsPayload {
  samples: MetricSample[]
  /** Whether the rows are hourly buckets or raw samples. */
  granularity: string
  since: string
  until: string
}

/** The windows the API accepts. */
export type MetricRange = '1h' | '6h' | '24h' | '7d' | '30d'

export const fetchMetrics = (query: {
  range: MetricRange
  route?: string
  instance?: string
}): Promise<MetricsPayload> => {
  const params = new URLSearchParams({ range: query.range })
  if (query.route) params.set('route', query.route)
  if (query.instance) params.set('instance', query.instance)
  return request(`/api/metrics?${params.toString()}`)
}

// ---- the connection log -----------------------------------------------------

/**
 * One finished connection.
 *
 * `result` is the classification the proxy made, so the panel can filter on an
 * outcome rather than pattern-matching an error string.
 */
export interface SessionLog {
  id: number
  started_at: string
  ended_at: string
  duration_ms: number
  client_ip: string
  host: string
  raw_host: string
  protocol: number
  intent: number
  route: string
  instance: string
  backend: string
  player: string
  bytes_up: number
  bytes_down: number
  result: string
  error: string
}

export interface LogQuery {
  result?: string
  player?: string
  host?: string
  route?: string
  since?: string
  limit?: number
  offset?: number
}

export interface LogsPayload {
  logs: SessionLog[]
  total: number
  /** The outcomes this build produces, so the filter cannot offer a stale value. */
  results: string[]
}

export const fetchLogs = (query: LogQuery = {}): Promise<LogsPayload> => {
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(query)) {
    // An empty filter means "no filter", not "match the empty string", which would
    // silently return nothing.
    if (value === undefined || value === null || value === '') continue
    params.set(key, String(value))
  }
  const suffix = params.toString()
  return request(`/api/logs${suffix ? `?${suffix}` : ''}`)
}

// ---- accounts and roles -----------------------------------------------------

export interface UsersPayload {
  users: UserAccount[]
  roles: RoleView[]
  permissions: string[]
}

export const fetchUsers = (): Promise<UsersPayload> => request('/api/users')

export const createUser = (body: {
  username: string
  password: string
  role: string
}): Promise<{ users: UserAccount[] }> =>
  request('/api/users', { method: 'POST', body: JSON.stringify(body) })

export const updateUser = (
  id: number,
  body: { role?: string; disabled?: boolean },
): Promise<{ users: UserAccount[] }> =>
  request(`/api/users/${id}`, { method: 'PUT', body: JSON.stringify(body) })

export const resetUserPassword = (
  id: number,
  password: string,
): Promise<{ users: UserAccount[] }> =>
  request(`/api/users/${id}/password`, {
    method: 'POST',
    body: JSON.stringify({ password }),
  })

export const deleteUser = (id: number): Promise<{ users: UserAccount[] }> =>
  request(`/api/users/${id}`, { method: 'DELETE' })

export interface RolesPayload {
  roles: RoleView[]
  permissions: string[]
}

export const fetchRoles = (): Promise<RolesPayload> => request('/api/roles')

export const createRole = (body: {
  name: string
  permissions: string[]
  all_instances: boolean
  instances: string[]
}): Promise<RolesPayload> => request('/api/roles', { method: 'POST', body: JSON.stringify(body) })

export const updateRole = (
  name: string,
  body: { permissions: string[]; all_instances: boolean; instances: string[] },
): Promise<RolesPayload> =>
  request(`/api/roles/${encodeURIComponent(name)}`, {
    method: 'PUT',
    body: JSON.stringify(body),
  })

export const deleteRole = (name: string): Promise<RolesPayload> =>
  request(`/api/roles/${encodeURIComponent(name)}`, { method: 'DELETE' })

/**
 * Changes the caller's own password.
 *
 * The server revokes every session including this one and issues a replacement,
 * so the response means "your browser has already been given a new cookie" rather
 * than "now sign in again".
 */
export const changeOwnPassword = (
  current: string,
  next: string,
): Promise<{ expires_at: string; rotated: boolean }> =>
  request('/api/auth/password', {
    method: 'POST',
    body: JSON.stringify({ current, next }),
  })
