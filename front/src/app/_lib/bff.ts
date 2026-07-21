import "server-only";

const DEFAULT_BACKEND_API_BASE_URL = "http://localhost:8080";
const UPSTREAM_TIMEOUT_MS = 10_000;

function backendBaseUrl() {
  return (process.env.BACKEND_API_BASE_URL ?? DEFAULT_BACKEND_API_BASE_URL).replace(/\/$/, "");
}

function upstreamError(message: string, status = 502) {
  return Response.json(
    { error: message },
    { status, headers: { "cache-control": "no-store" } },
  );
}

export async function requestBackend(path: string, init?: RequestInit) {
  try {
    const response = await fetch(`${backendBaseUrl()}${path}`, {
      ...init,
      cache: "no-store",
      signal: AbortSignal.timeout(UPSTREAM_TIMEOUT_MS),
      headers: {
        Accept: "application/json",
        ...init?.headers,
      },
    });

    return new Response(response.body, {
      status: response.status,
      headers: {
        "cache-control": "no-store",
        "content-type": response.headers.get("content-type") ?? "application/json; charset=utf-8",
      },
    });
  } catch {
    return upstreamError("后端服务暂时不可用");
  }
}

export async function proxyJsonRequest(request: Request, path: string) {
  let body: string;
  try {
    body = await request.text();
  } catch {
    return upstreamError("无法读取请求体", 400);
  }

  return requestBackend(path, {
    method: request.method,
    body,
    headers: { "Content-Type": "application/json" },
  });
}

export function jsonError(message: string, status: number) {
  return upstreamError(message, status);
}
