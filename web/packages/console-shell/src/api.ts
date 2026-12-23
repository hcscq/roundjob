import type { LogStreamEvent } from './types';

const TOKEN_STORAGE_KEY = 'roundjob_token';
const CSRF_COOKIE_NAME = 'roundjob_csrf';

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

export function readCookie(name: string): string {
  if (typeof document === 'undefined' || !document.cookie) {
    return '';
  }
  const parts = document.cookie.split(';');
  for (const part of parts) {
    const idx = part.indexOf('=');
    if (idx <= 0) continue;
    const k = part.slice(0, idx).trim();
    if (k === name) {
      return decodeURIComponent(part.slice(idx + 1).trim());
    }
  }
  return '';
}

export function getStoredToken(): string {
  if (typeof localStorage === 'undefined') return '';
  return localStorage.getItem(TOKEN_STORAGE_KEY) || '';
}

export function setStoredToken(token: string): void {
  if (typeof localStorage === 'undefined') return;
  if (token) {
    localStorage.setItem(TOKEN_STORAGE_KEY, token);
  } else {
    localStorage.removeItem(TOKEN_STORAGE_KEY);
  }
}

export function buildHeaders(method: string, extra?: Record<string, string>): Headers {
  const headers = new Headers(extra || {});
  const tok = getStoredToken();
  if (tok && !headers.has('Authorization')) {
    headers.set('Authorization', `Bearer ${tok}`);
  }
  const m = method.toUpperCase();
  if (m !== 'GET' && m !== 'HEAD' && m !== 'OPTIONS') {
    const csrf = readCookie(CSRF_COOKIE_NAME);
    if (csrf && !headers.has('X-CSRF-Token')) {
      headers.set('X-CSRF-Token', csrf);
    }
  }
  return headers;
}

export async function requestJSON<T>(
  path: string,
  options: { method?: string; body?: unknown; signal?: AbortSignal } = {},
): Promise<T> {
  const method = (options.method || 'GET').toUpperCase();
  const headers = buildHeaders(method);
  let body: string | undefined;
  if (options.body !== undefined) {
    headers.set('Content-Type', 'application/json');
    body = typeof options.body === 'string' ? options.body : JSON.stringify(options.body);
  }

  const res = await fetch(path, {
    method,
    headers,
    body,
    credentials: 'same-origin',
    signal: options.signal,
  });

  if (res.status === 204) {
    return undefined as T;
  }

  const text = await res.text();
  let parsed: unknown = null;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = text;
    }
  }

  if (!res.ok) {
    const errMsg =
      typeof parsed === 'object' && parsed !== null && 'error' in parsed
        ? String((parsed as { error: unknown }).error)
        : text || `HTTP ${res.status}`;
    throw new ApiError(res.status, errMsg);
  }
  return parsed as T;
}

export interface StreamSSEOptions {
  signal?: AbortSignal;
  onEvent: (eventName: string, data: LogStreamEvent) => void;
  onError?: (err: Error) => void;
}

export async function streamSSE(path: string, opts: StreamSSEOptions): Promise<void> {
  const headers = buildHeaders('GET', { Accept: 'text/event-stream' });
  const res = await fetch(path, {
    method: 'GET',
    headers,
    credentials: 'same-origin',
    signal: opts.signal,
  });

  if (!res.ok) {
    const text = await res.text().catch(() => '');
    let msg = text || `HTTP ${res.status}`;
    try {
      const obj = JSON.parse(text);
      if (obj && obj.error) msg = String(obj.error);
    } catch {
      // keep raw text
    }
    throw new ApiError(res.status, msg);
  }
  if (!res.body) {
    throw new Error('Streaming response body unavailable');
  }

  const reader = res.body.getReader();
  const decoder = new TextDecoder('utf-8');
  let buffer = '';

  const dispatchBlock = (block: string) => {
    const lines = block.split(/\r?\n/);
    let eventName = 'log';
    const dataLines: string[] = [];
    for (const line of lines) {
      if (!line || line.startsWith(':')) continue;
      if (line.startsWith('event:')) {
        eventName = line.slice(6).trim();
      } else if (line.startsWith('data:')) {
        dataLines.push(line.slice(5).trimStart());
      }
    }
    if (dataLines.length === 0) return;
    const raw = dataLines.join('\n');
    try {
      const parsed = JSON.parse(raw) as LogStreamEvent;
      opts.onEvent(eventName, parsed);
    } catch {
      opts.onEvent(eventName, { lines: [raw] });
    }
  };

  try {
    while (true) {
      const { value, done } = await reader.read();
      if (done) {
        if (buffer.trim()) {
          dispatchBlock(buffer);
        }
        break;
      }
      buffer += decoder.decode(value, { stream: true });
      let sepIdx = buffer.indexOf('\n\n');
      while (sepIdx >= 0) {
        const block = buffer.slice(0, sepIdx);
        buffer = buffer.slice(sepIdx + 2);
        dispatchBlock(block);
        sepIdx = buffer.indexOf('\n\n');
      }
    }
  } catch (err) {
    if (opts.signal?.aborted) return;
    const e = err instanceof Error ? err : new Error(String(err));
    opts.onError?.(e);
    throw e;
  }
}
