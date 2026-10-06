/** Typed client for the larxy panel API. */

export interface User {
  id: number
  username: string
}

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

export interface RouteView extends Counters {
  name: string
  hosts: string[]
  wildcards: string[]
  instances: string[]
  lb: string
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
