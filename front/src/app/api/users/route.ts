import { proxyJsonRequest, requestBackend } from "../../_lib/bff";

export async function GET() {
  return requestBackend("/api/users");
}

export async function POST(request: Request) {
  return proxyJsonRequest(request, "/api/users");
}
