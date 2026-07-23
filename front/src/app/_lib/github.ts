export type UserProfile = {
  id: string;
  github_username: string;
  name: string;
  bio: string;
  avatar_url: string;
  profile_url: string;
  company: string;
  location: string;
  blog: string;
  email: string;
  status: "pending" | "processing" | "succeeded" | "failed";
  error_message: string;
  created_at: string;
  updated_at: string;
};

export type GitHubUser = {
  login: string;
  name: string | null;
  bio: string | null;
  avatar_url: string;
  html_url: string;
  company: string | null;
  location: string | null;
  blog: string | null;
  email: string | null;
  public_repos: number;
  followers: number;
  following: number;
};

export const RECORD_COUNT_EVENT = "github-insight:record-count";

export function announceRecordCount(count: number) {
  window.dispatchEvent(new CustomEvent<number>(RECORD_COUNT_EVENT, { detail: count }));
}

export async function apiRequest<T>(path: string, options?: RequestInit): Promise<T> {
  const response = await fetch(path, {
    ...options,
    headers: { "Content-Type": "application/json", ...options?.headers },
  });
  if (!response.ok) {
    const body = await response.json().catch(() => null) as { error?: string } | null;
    throw new Error(body?.error || `请求失败（${response.status}）`);
  }
  return response.status === 204 ? (undefined as T) : response.json();
}

export function toPayload(user: GitHubUser | UserProfile) {
  if ("login" in user) {
    return { github_username: user.login, name: user.name ?? "", bio: user.bio ?? "", avatar_url: user.avatar_url, profile_url: user.html_url, company: user.company ?? "", location: user.location ?? "", blog: user.blog ?? "", email: user.email ?? "" };
  }
  return { github_username: user.github_username, name: user.name, bio: user.bio, avatar_url: user.avatar_url, profile_url: user.profile_url, company: user.company, location: user.location, blog: user.blog, email: user.email };
}
