import { proxyJsonRequest, requestBackend } from "../../../_lib/bff";

type UserRouteContext = {
  params: Promise<{ id: string }>;
};

export async function PUT(request: Request, { params }: UserRouteContext) {
  const { id } = await params;
  return proxyJsonRequest(request, `/api/users/${encodeURIComponent(id)}`);
}

export async function DELETE(_request: Request, { params }: UserRouteContext) {
  const { id } = await params;
  return requestBackend(`/api/users/${encodeURIComponent(id)}`, { method: "DELETE" });
}
