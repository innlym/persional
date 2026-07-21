"use client";

import Image from "next/image";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { Icon } from "./_components/icon";
import { Modal } from "./_components/modal";
import { apiRequest, GitHubUser, UserProfile } from "./_lib/github";

export default function HomePage() {
  const router = useRouter();
  const [token, setToken] = useState("");
  const [showToken, setShowToken] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [result, setResult] = useState<{ github: GitHubUser; saved: UserProfile } | null>(null);
  const [error, setError] = useState("");

  async function handleLookup() {
    if (submitting) return;
    if (!token.trim()) { setError("请输入 GitHub Personal Access Token"); return; }
    setSubmitting(true);
    setError("");
    try {
      const lookup = await apiRequest<{ github: GitHubUser; saved: UserProfile }>("/api/github/profile", {
        method: "POST",
        body: JSON.stringify({ token: token.trim() }),
      });
      setResult(lookup);
      setToken("");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "查询失败，请稍后重试");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <section className="home-panel">
      <div className="hero-copy">
        <span className="eyebrow"><span>✦</span> GITHUB PROFILE EXPLORER</span>
        <h1>发现你的<br/><em>GitHub 身份</em></h1>
        <p>输入你的 Personal Access Token，快速获取 GitHub 个人账户信息，并安全保存查询结果。</p>
        <div className="trust-row"><span><Icon name="lock" size={15}/>Token 仅用于本次查询</span><span>•</span><span>不会被存储或分享</span></div>
      </div>

      <div className="lookup-card">
        <div className="card-icon"><Icon name="github" size={29}/></div>
        <div className="card-heading"><h2>查询 GitHub 账户</h2><p>使用 Personal Access Token 获取账户资料</p></div>
        <form onSubmit={(event) => { event.preventDefault(); void handleLookup(); }}>
          <label htmlFor="token">Personal Access Token</label>
          <div className={`token-input ${error ? "invalid" : ""}`}><Icon name="lock" size={19}/><input id="token" value={token} onChange={(event) => { setToken(event.target.value); setError(""); }} type={showToken ? "text" : "password"} placeholder="github_pat_xxxxxxxxxxxxxxxxxxxx" autoComplete="off"/><button type="button" aria-label={showToken ? "隐藏 Token" : "显示 Token"} onClick={() => setShowToken(!showToken)}><Icon name={showToken ? "eyeOff" : "eye"} size={19}/></button></div>
          {error && <p className="form-error"><Icon name="alert" size={14}/>{error}</p>}
          <div className="hint"><span>在哪里获取 Token？</span><a href="https://github.com/settings/tokens" target="_blank" rel="noreferrer">前往 GitHub 设置 <Icon name="arrow" size={13}/></a></div>
          <button className="primary-button" disabled={submitting}>{submitting ? <><span className="spinner"/>正在查询并保存...</> : <>查询账户信息 <Icon name="arrow" size={18}/></>}</button>
        </form>
        <div className="secure-note"><span className="shield"><Icon name="check" size={14}/></span><div><b>安全查询</b><p>Token 直接发送至 GitHub API，本服务不会记录。</p></div></div>
      </div>

      {result && <Modal label="查询成功" onClose={() => setResult(null)}><button className="modal-close" onClick={() => setResult(null)} aria-label="关闭"><Icon name="close"/></button><div className="success-mark"><Icon name="check" size={23}/></div><p className="modal-kicker">查询成功 · 已保存</p><div className="profile-summary"><Image src={result.github.avatar_url} alt={`${result.github.login} 的头像`} width={88} height={88}/><h2>{result.github.name || result.github.login}</h2><a href={result.github.html_url} target="_blank" rel="noreferrer">@{result.github.login}</a><p>{result.github.bio || "这个用户还没有填写个人简介。"}</p></div><div className="stats"><span><b>{result.github.public_repos}</b>公开仓库</span><span><b>{result.github.followers}</b>关注者</span><span><b>{result.github.following}</b>正在关注</span></div><div className="profile-details">{result.github.company && <span><Icon name="building" size={16}/>{result.github.company}</span>}{result.github.location && <span><Icon name="map" size={16}/>{result.github.location}</span>}{result.github.email && <span><Icon name="mail" size={16}/>{result.github.email}</span>}{result.github.blog && <a href={result.github.blog.startsWith("http") ? result.github.blog : `https://${result.github.blog}`} target="_blank" rel="noreferrer"><Icon name="link" size={16}/>{result.github.blog}</a>}</div><div className="modal-actions"><button className="secondary-button" onClick={() => setResult(null)}>关闭</button><button className="primary-button" onClick={() => { setResult(null); router.push("/records"); }}>查看查询记录 <Icon name="arrow" size={16}/></button></div></Modal>}
    </section>
  );
}
