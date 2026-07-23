"use client";

import { useRouter } from "next/navigation";
import { useState } from "react";
import { Icon } from "./_components/icon";
import { Modal } from "./_components/modal";
import { apiRequest, UserProfile } from "./_lib/github";

export default function HomePage() {
  const router = useRouter();
  const [username, setUsername] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [submittedTask, setSubmittedTask] = useState<UserProfile | null>(null);
  const [error, setError] = useState("");

  async function handleLookup() {
    if (submitting) return;
    if (!username.trim()) { setError("请输入 GitHub 用户名"); return; }
    setSubmitting(true);
    setError("");
    try {
      const result = await apiRequest<{ message: string; task: UserProfile }>("/api/github/profile", {
        method: "POST",
        body: JSON.stringify({ username: username.trim() }),
      });
      setSubmittedTask(result.task);
      setUsername("");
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
        <h1>探索任意<br/><em>GitHub 用户</em></h1>
        <p>输入 GitHub 用户名，快速获取公开账户信息，并保存查询结果。</p>
        <div className="trust-row"><span><Icon name="search" size={15}/>按用户名精准查询</span><span>•</span><span>数据由 GitHub API 提供</span></div>
      </div>

      <div className="lookup-card">
        <div className="card-icon"><Icon name="github" size={29}/></div>
        <div className="card-heading"><h2>查询 GitHub 用户</h2><p>输入账号即可获取公开资料</p></div>
        <form onSubmit={(event) => { event.preventDefault(); void handleLookup(); }}>
          <label htmlFor="username">GitHub 用户名</label>
          <div className={`lookup-input ${error ? "invalid" : ""}`}><Icon name="search" size={19}/><input id="username" value={username} onChange={(event) => { setUsername(event.target.value); setError(""); }} type="text" placeholder="例如：octocat" autoComplete="off" autoCapitalize="none" spellCheck={false}/></div>
          {error && <p className="form-error"><Icon name="alert" size={14}/>{error}</p>}
          <div className="hint"><span>支持查询任意公开 GitHub 账户</span><span>最长 39 个字符</span></div>
          <button className="primary-button" disabled={submitting}>{submitting ? <><span className="spinner"/>正在提交任务...</> : <>提交查询任务 <Icon name="arrow" size={18}/></>}</button>
        </form>
        <div className="secure-note"><span className="shield"><Icon name="check" size={14}/></span><div><b>安全查询</b><p>访问凭证由服务端配置，不会发送到浏览器。</p></div></div>
      </div>

      {submittedTask && <Modal label="任务已提交" onClose={() => setSubmittedTask(null)}><button className="modal-close" onClick={() => setSubmittedTask(null)} aria-label="关闭"><Icon name="close"/></button><div className="success-mark"><Icon name="check" size={23}/></div><p className="modal-kicker">任务已提交</p><div className="profile-summary"><h2>@{submittedTask.github_username}</h2><p>查询正在后台异步处理，可前往查询记录查看最新状态。</p></div><div className="modal-actions"><button className="secondary-button" onClick={() => setSubmittedTask(null)}>关闭</button><button className="primary-button" onClick={() => { setSubmittedTask(null); router.push("/records"); }}>查看查询记录 <Icon name="arrow" size={16}/></button></div></Modal>}
    </section>
  );
}
