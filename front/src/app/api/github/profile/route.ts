import { proxyJsonRequest } from "../../../_lib/bff";

export function POST(request: Request) {
  return proxyJsonRequest(request, "/api/github/profile");
}
