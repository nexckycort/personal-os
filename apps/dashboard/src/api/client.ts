import type { ApiErrorBody, ApiError as WireError } from "./types.gen";

/** Error raised for any non-2xx API response. */
export class ApiError extends Error {
  readonly code: string;
  readonly status: number;
  readonly details: Record<string, unknown> | undefined;
  constructor(status: number, err: WireError) {
    super(err.message);
    this.code = err.code;
    this.status = status;
    this.details = err.details;
  }
}

// The CSRF token lives only in memory (never localStorage). It is obtained
// from GET /api/session after the cookie-based login.
let csrfToken = "";
export function setCSRFToken(t: string) {
  csrfToken = t;
}

export async function api<T>(path: string, init: { method?: string; body?: unknown; signal?: AbortSignal } = {}): Promise<T> {
  const method = init.method ?? "GET";
  const headers: Record<string, string> = { Accept: "application/json" };
  if (method !== "GET") headers["X-CSRF-Token"] = csrfToken;
  if (init.body !== undefined) headers["Content-Type"] = "application/json";
  let res: Response;
  try {
    res = await fetch(path, {
      method,
      headers,
      credentials: "same-origin",
      body: init.body === undefined ? undefined : JSON.stringify(init.body),
      signal: init.signal,
    });
  } catch (e) {
    if (e instanceof DOMException && e.name === "AbortError") throw e;
    throw new ApiError(0, { code: "NETWORK", message: "Dashboard server unreachable" });
  }
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  let data: unknown = undefined;
  try {
    data = text ? JSON.parse(text) : undefined;
  } catch {
    throw new ApiError(res.status, { code: "BAD_RESPONSE", message: `Unexpected response (${res.status})` });
  }
  if (!res.ok) {
    // Execute returns an ExecuteResponse even on failure; let callers see it.
    if (data && typeof data === "object" && "execution_id" in data) return data as T;
    const body = data as ApiErrorBody | undefined;
    throw new ApiError(res.status, body?.error ?? { code: "HTTP_" + res.status, message: res.statusText });
  }
  return data as T;
}
