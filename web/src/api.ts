export class ApiError extends Error {
  status: number
  code?: string
  details: string[]

  constructor(status: number, message: string, code?: string, details?: string[]) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.details = details ?? []
  }
}

interface RequestOptions {
  method?: string
  body?: unknown
  formData?: FormData
  headers?: Record<string, string>
  raw?: boolean
}

async function request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json', ...(opts.headers ?? {}) }
  let body: BodyInit | undefined
  if (opts.formData) {
    body = opts.formData
  } else if (opts.body !== undefined) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify(opts.body)
  }

  const resp = await fetch(path, {
    method: opts.method ?? 'GET',
    headers,
    body,
    credentials: 'same-origin',
  })

  const contentType = resp.headers.get('Content-Type') ?? ''
  if (opts.raw) {
    if (!resp.ok) throw await toError(resp)
    return resp as unknown as T
  }
  if (contentType.includes('application/json')) {
    const data = await resp.json().catch(() => ({}))
    if (!resp.ok) {
      throw new ApiError(resp.status, data.error ?? resp.statusText, data.code, data.details)
    }
    return data as T
  }
  if (!resp.ok) throw await toError(resp)
  return (await resp.text()) as unknown as T
}

async function toError(resp: Response): Promise<ApiError> {
  const text = await resp.text().catch(() => '')
  return new ApiError(resp.status, text || resp.statusText)
}

export const api = {
  get: <T>(path: string) => request<T>(path),
  post: <T>(path: string, body?: unknown) => request<T>(path, { method: 'POST', body }),
  put: <T>(path: string, body?: unknown) => request<T>(path, { method: 'PUT', body }),
  patch: <T>(path: string, body?: unknown) => request<T>(path, { method: 'PATCH', body }),
  del: <T>(path: string) => request<T>(path, { method: 'DELETE' }),
  upload: <T>(path: string, formData: FormData) => request<T>(path, { method: 'POST', formData }),
  raw: (path: string) => request<Response>(path, { raw: true }),
}

export interface LogStreamHandlers {
  onLine: (line: { seq: number; ts: string; level: string; stage: string; line: string }) => void
  onEnd?: (status: string) => void
  onError?: (err: Event) => void
}

/**
 * Subscribes to a job's SSE log stream. The browser reconnects automatically
 * until `close()` is called, resuming from the last sequence number.
 */
export function openLogStream(jobId: string, afterSeq: number, handlers: LogStreamHandlers): () => void {
  let closed = false
  let source: EventSource | null = null
  let seq = afterSeq

  const connect = () => {
    if (closed) return
    source = new EventSource(`/api/v1/jobs/${encodeURIComponent(jobId)}/logs/stream?after_seq=${seq}`)
    source.onmessage = (ev) => {
      try {
        const line = JSON.parse(ev.data)
        if (typeof line.seq === 'number' && line.seq > seq) seq = line.seq
        handlers.onLine(line)
      } catch {
        /* ignore malformed frames */
      }
    }
    source.addEventListener('end', (ev) => {
      let status = ''
      try {
        status = JSON.parse((ev as MessageEvent).data).status
      } catch {
        /* ignore */
      }
      closed = true
      source?.close()
      handlers.onEnd?.(status)
    })
    source.onerror = (ev) => {
      if (closed) return
      handlers.onError?.(ev)
      // EventSource retries on its own; resume from the last received seq.
      source?.close()
      if (!closed) window.setTimeout(connect, 1500)
    }
  }
  connect()

  return () => {
    closed = true
    source?.close()
  }
}

export function download(path: string) {
  const a = document.createElement('a')
  a.href = path
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
}
