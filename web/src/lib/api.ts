export type ApiFailure = {
  code?: string;
  message?: string;
  fields?: Record<string, string>;
};

export class ApiError extends Error {
  status: number;
  code: string;
  fields?: Record<string, string>;

  constructor(status: number, error?: ApiFailure) {
    super(error?.message || 'Не удалось выполнить запрос. Попробуйте ещё раз.');
    this.name = 'ApiError';
    this.status = status;
    this.code = error?.code || 'request_failed';
    this.fields = error?.fields;
  }
}

type RequestOptions = {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
  body?: unknown;
  csrfToken?: string;
  signal?: AbortSignal;
};

export async function api<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const method = options.method || 'GET';
  const headers = new Headers({ Accept: 'application/json' });
  let body: BodyInit | undefined;

  if (options.body instanceof FormData) {
    body = options.body;
  } else if (options.body !== undefined) {
    headers.set('Content-Type', 'application/json');
    body = JSON.stringify(options.body);
  }

  if (!['GET', 'HEAD', 'OPTIONS'].includes(method) && options.csrfToken) {
    headers.set('X-CSRF-Token', options.csrfToken);
  }

  const response = await fetch(path.startsWith('/api/') ? path : `/api${path}`, {
    method,
    headers,
    body,
    credentials: 'include',
    cache: 'no-store',
    signal: options.signal,
  });

  if (!response.ok) {
    let payload: { error?: ApiFailure } | undefined;
    try {
      payload = await response.json() as { error?: ApiFailure };
    } catch {
      // Some infrastructure errors do not return JSON.
    }
    throw new ApiError(response.status, payload?.error);
  }

  if (response.status === 204) return undefined as T;
  return await response.json() as T;
}
