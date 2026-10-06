/** Typed client for the larxy panel API. */

export interface User {
  id: number
  username: string
}

export interface LoginResponse {
  user: User
  expires_at: string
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
  database: {
    path: string
  }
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
