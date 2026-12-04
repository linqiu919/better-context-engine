let csrfToken = ''
let onUnauthorized: (() => void) | null = null
let csrfRefresh: Promise<string> | null = null

export const setCSRF = (token: string) => { csrfToken = token }
export const setUnauthorizedHandler = (fn: (() => void) | null) => { onUnauthorized = fn }

export class ApiError extends Error {
  readonly status: number
  readonly code?: string
  readonly retryAfter?: number
  constructor(status: number, message: string, code?: string, retryAfter?: number) {
    super(message || `HTTP ${status}`)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.retryAfter = retryAfter
  }
}

// Preserve the name used by the Git repository UI while the shared client
// follows upstream's ApiError naming.
export { ApiError as APIError }

function parseRetryAfter(raw: string | null): number | undefined {
  if (!raw) return undefined
  const secs = Number(raw)
  if (Number.isFinite(secs) && secs > 0) return Math.ceil(secs)
  const dateMs = Date.parse(raw)
  if (Number.isFinite(dateMs)) {
    const diff = Math.ceil((dateMs - Date.now()) / 1000)
    return diff > 0 ? diff : undefined
  }
  return undefined
}

async function refreshCSRFToken(): Promise<string> {
  if (!csrfRefresh) {
    csrfRefresh = fetch('/api/v1/me', { credentials: 'same-origin' })
      .then(async res => {
        if (!res.ok) return ''
        const data = await res.json().catch(() => null)
        const next = typeof data?.csrf_token === 'string' ? data.csrf_token : ''
        if (next) csrfToken = next
        return next
      })
      .catch(() => '')
      .finally(() => { csrfRefresh = null })
  }
  return csrfRefresh
}

async function requestOnce(path: string, options: RequestInit): Promise<Response> {
  const headers = new Headers(options.headers)
  if (options.body && !headers.has('Content-Type')) headers.set('Content-Type', 'application/json')
  const method = (options.method || 'GET').toUpperCase()
  if (csrfToken && method !== 'GET' && method !== 'HEAD') headers.set('X-CSRF-Token', csrfToken)
  return fetch(path, { ...options, headers, credentials: 'same-origin' })
}

export async function api<T>(path: string, options: RequestInit = {}): Promise<T> {
  const method = (options.method || 'GET').toUpperCase()
  let response = await requestOnce(path, options)

  // On stale CSRF token for a mutating request, refresh /api/v1/me once and retry.
  if (response.status === 403 && method !== 'GET' && method !== 'HEAD' && !path.startsWith('/api/v1/auth/')) {
    const body = await response.clone().json().catch(() => null)
    const msg = typeof body?.error === 'string' ? body.error : ''
    if (/csrf/i.test(msg)) {
      const fresh = await refreshCSRFToken()
      if (fresh) response = await requestOnce(path, options)
    }
  }

  if (!response.ok) {
    const body = await response.json().catch(() => null)
    const code = typeof body?.code === 'string' ? body.code : undefined
    const retryAfter = response.status === 429 ? parseRetryAfter(response.headers.get('Retry-After')) : undefined
    let message = (typeof body?.error === 'string' && body.error.trim())
      || (response.statusText && response.statusText.trim())
      || `HTTP ${response.status}`
    if (response.status === 429 && retryAfter && !/\b\d+\s*s\b|second|midnight/i.test(message)) {
      message = `${message} (${retryAfter}s)`
    }
    if (response.status === 401 && !path.startsWith('/api/v1/auth/') && path !== '/api/v1/me') {
      csrfToken = ''
      onUnauthorized?.()
    }
    throw new ApiError(response.status, message, code, retryAfter)
  }

  if (response.status === 204) return undefined as T
  const text = await response.text()
  if (!text) return undefined as T
  return JSON.parse(text) as T
}

export function jsonBody(value: unknown): Pick<RequestInit, 'body'> { return { body: JSON.stringify(value) } }

