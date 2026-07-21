import type { GitHubUser, UserProfile } from "../../../_lib/github";
import { jsonError, requestBackend } from "../../../_lib/bff";

const GITHUB_USER_URL = "https://api.github.com/user";
const GITHUB_TIMEOUT_MS = 10_000;
const MAX_TOKEN_LENGTH = 512;

type LookupRequest = {
  token?: unknown;
};

function toPayload(user: GitHubUser) {
  return {
    github_username: user.login,
    name: user.name ?? "",
    bio: user.bio ?? "",
    avatar_url: user.avatar_url,
    profile_url: user.html_url,
    company: user.company ?? "",
    location: user.location ?? "",
    blog: user.blog ?? "",
    email: user.email ?? "",
  };
}

export async function POST(request: Request) {
  let input: LookupRequest;
  try {
    input = await request.json() as LookupRequest;
  } catch {
    return jsonError("请求体必须是有效的 JSON", 400);
  }

  const token = typeof input.token === "string" ? input.token.trim() : "";
  if (!token) return jsonError("请输入 GitHub Personal Access Token", 400);
  if (token.length > MAX_TOKEN_LENGTH) return jsonError("Token 格式无效", 400);

  let githubResponse: Response;
  try {
    githubResponse = await fetch(GITHUB_USER_URL, {
      cache: "no-store",
      signal: AbortSignal.timeout(GITHUB_TIMEOUT_MS),
      headers: {
        Accept: "application/vnd.github+json",
        Authorization: `Bearer ${token}`,
        "X-GitHub-Api-Version": "2022-11-28",
      },
    });
  } catch {
    return jsonError("GitHub 服务暂时不可用，请稍后重试", 502);
  }

  if (!githubResponse.ok) {
    if (githubResponse.status === 401) return jsonError("Token 无效或已过期，请检查后重试", 401);
    if (githubResponse.status === 403) return jsonError("GitHub API 请求受限，请稍后重试", 403);
    return jsonError(`GitHub 查询失败（${githubResponse.status}）`, 502);
  }

  const github = await githubResponse.json() as GitHubUser;
  if (!github.login) return jsonError("GitHub 返回了无效的账户信息", 502);

  const savedResponse = await requestBackend("/api/users", {
    method: "POST",
    body: JSON.stringify(toPayload(github)),
    headers: { "Content-Type": "application/json" },
  });

  if (!savedResponse.ok) return savedResponse;

  const saved = await savedResponse.json() as UserProfile;
  return Response.json(
    { github, saved },
    { status: savedResponse.status, headers: { "cache-control": "no-store" } },
  );
}
