"use client";

import Image from "next/image";
import Link from "next/link";
import { FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import { Icon } from "../_components/icon";
import { Modal } from "../_components/modal";
import { announceRecordCount, apiRequest, toPayload, UserProfile } from "../_lib/github";

const statusLabels: Record<UserProfile["status"], string> = {
  pending: "等待处理",
  processing: "查询中",
  succeeded: "查询成功",
  failed: "查询失败",
};

export default function RecordsPage() {
  const [records, setRecords] = useState<UserProfile[]>([]);
  const [loadingRecords, setLoadingRecords] = useState(true);
  const [recordsError, setRecordsError] = useState("");
  const [query, setQuery] = useState("");
  const [editing, setEditing] = useState<UserProfile | null>(null);
  const [deleting, setDeleting] = useState<UserProfile | null>(null);
  const [savingEdit, setSavingEdit] = useState(false);
  const [deletingRecord, setDeletingRecord] = useState(false);

  const loadRecords = useCallback(async () => {
    setLoadingRecords(true);
    setRecordsError("");
    try {
      const data = await apiRequest<{ users: UserProfile[] }>("/api/users");
      setRecords(data.users);
      announceRecordCount(data.users.length);
    } catch (reason) {
      setRecordsError(reason instanceof Error ? reason.message : "记录加载失败");
    } finally {
      setLoadingRecords(false);
    }
  }, []);

  useEffect(() => {
    let active = true;
    apiRequest<{ users: UserProfile[] }>("/api/users")
      .then((data) => { if (active) { setRecords(data.users); announceRecordCount(data.users.length); } })
      .catch((reason: unknown) => { if (active) setRecordsError(reason instanceof Error ? reason.message : "记录加载失败"); })
      .finally(() => { if (active) setLoadingRecords(false); });
    return () => { active = false; };
  }, []);

  const filteredRecords = useMemo(() => {
    const keyword = query.trim().toLowerCase();
    if (!keyword) return records;
    return records.filter((item) => [item.github_username, item.name, item.company, item.location, item.email].some((value) => value.toLowerCase().includes(keyword)));
  }, [records, query]);

  async function handleEdit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!editing) return;
    setSavingEdit(true);
    try {
      const form = new FormData(event.currentTarget);
      const updated = { ...editing, github_username: String(form.get("github_username")), name: String(form.get("name")), bio: String(form.get("bio")), company: String(form.get("company")), location: String(form.get("location")), blog: String(form.get("blog")), email: String(form.get("email")) };
      const saved = await apiRequest<UserProfile>(`/api/users/${editing.id}`, { method: "PUT", body: JSON.stringify(toPayload(updated)) });
      setRecords((items) => items.map((item) => item.id === saved.id ? saved : item));
      setEditing(null);
    } catch (reason) {
      setRecordsError(reason instanceof Error ? reason.message : "编辑失败");
    } finally { setSavingEdit(false); }
  }

  async function handleDelete() {
    if (!deleting) return;
    setDeletingRecord(true);
    try {
      await apiRequest<void>(`/api/users/${deleting.id}`, { method: "DELETE" });
      const nextRecords = records.filter((item) => item.id !== deleting.id);
      setRecords(nextRecords);
      announceRecordCount(nextRecords.length);
      setDeleting(null);
    } catch (reason) {
      setRecordsError(reason instanceof Error ? reason.message : "删除失败");
      setDeleting(null);
    } finally { setDeletingRecord(false); }
  }

  return (
    <section className="records-panel">
      <div className="records-header"><div><span className="eyebrow"><span>✦</span> QUERY TASKS</span><h1>查询记录</h1><p>查看全部 GitHub 查询任务及其处理状态</p></div><button className="refresh-button" onClick={() => void loadRecords()} disabled={loadingRecords}><Icon name="refresh" size={17}/>刷新记录</button></div>
      <div className="records-toolbar"><div className="search-box"><Icon name="search" size={18}/><input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="搜索用户名、姓名、公司或地区..."/></div><span>共 <b>{filteredRecords.length}</b> 条记录</span></div>
      {recordsError && <div className="error-banner"><Icon name="alert" size={18}/><span>{recordsError}</span><button onClick={() => setRecordsError("")}><Icon name="close" size={16}/></button></div>}
      {loadingRecords ? <div className="records-state"><span className="spinner dark"/><p>正在加载查询记录...</p></div> : filteredRecords.length === 0 ? <div className="records-state empty"><div><Icon name={query ? "search" : "history"} size={28}/></div><h3>{query ? "没有匹配的记录" : "还没有查询记录"}</h3><p>{query ? "试试其他搜索关键词" : "返回首页提交 GitHub 查询，任务会显示在这里。"}</p>{!query && <Link href="/">开始第一次查询 <Icon name="arrow" size={16}/></Link>}</div> : <div className="records-grid">{filteredRecords.map((item) => <article className="record-card" key={item.id}><div className="record-top"><Image className="avatar" src={item.avatar_url || "/globe.svg"} alt={`${item.github_username} 的头像`} width={58} height={58}/><div className="record-identity"><h3>{item.name || item.github_username}</h3>{item.status === "succeeded" ? <a href={item.profile_url} target="_blank" rel="noreferrer">@{item.github_username}</a> : <span>@{item.github_username}</span>}</div><span className={`task-status ${item.status}`}>{statusLabels[item.status]}</span><div className="record-actions">{item.status === "succeeded" && <button aria-label={`编辑 ${item.github_username}`} onClick={() => setEditing(item)}><Icon name="edit" size={17}/></button>}<button className="danger" aria-label={`删除 ${item.github_username}`} onClick={() => setDeleting(item)}><Icon name="trash" size={17}/></button></div></div>{item.status === "succeeded" ? <>{item.bio && <p className="record-bio">{item.bio}</p>}<div className="record-meta">{item.company && <span><Icon name="building" size={15}/>{item.company}</span>}{item.location && <span><Icon name="map" size={15}/>{item.location}</span>}{item.email && <span><Icon name="mail" size={15}/>{item.email}</span>}</div></> : <div className={`task-message ${item.status}`}>{item.status === "failed" ? item.error_message || "查询任务处理失败" : item.status === "processing" ? "正在从 GitHub 获取账户资料…" : item.error_message || "任务正在队列中等待处理…"}</div>}<div className="record-footer"><span>提交于 {new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }).format(new Date(item.created_at))}</span>{item.status === "succeeded" && <a href={item.profile_url} target="_blank" rel="noreferrer">查看主页 <Icon name="arrow" size={13}/></a>}</div></article>)}</div>}

      {editing && <Modal label="编辑账户记录" onClose={() => setEditing(null)}><button className="modal-close" onClick={() => setEditing(null)} aria-label="关闭"><Icon name="close"/></button><div className="edit-title"><div className="card-icon small"><Icon name="edit" size={22}/></div><div><h2>编辑账户信息</h2><p>更新保存的 GitHub 资料</p></div></div><form className="edit-form" onSubmit={handleEdit}><div className="field-row"><label>GitHub 用户名<input name="github_username" defaultValue={editing.github_username} required/></label><label>姓名<input name="name" defaultValue={editing.name}/></label></div><label>个人简介<textarea name="bio" defaultValue={editing.bio} rows={3}/></label><div className="field-row"><label>公司<input name="company" defaultValue={editing.company}/></label><label>地区<input name="location" defaultValue={editing.location}/></label></div><div className="field-row"><label>邮箱<input name="email" type="email" defaultValue={editing.email}/></label><label>个人网站<input name="blog" type="url" defaultValue={editing.blog}/></label></div><div className="modal-actions"><button type="button" className="secondary-button" onClick={() => setEditing(null)}>取消</button><button className="primary-button" disabled={savingEdit}>{savingEdit ? "保存中..." : "保存修改"}</button></div></form></Modal>}

      {deleting && <Modal label="确认删除记录" onClose={() => setDeleting(null)}><button className="modal-close" onClick={() => setDeleting(null)} aria-label="关闭"><Icon name="close"/></button><div className="delete-dialog"><div className="delete-icon"><Icon name="trash" size={25}/></div><h2>删除这条记录？</h2><p>即将删除 <b>@{deleting.github_username}</b> 的账户信息。此操作无法撤销。</p><div className="modal-actions"><button className="secondary-button" onClick={() => setDeleting(null)}>取消</button><button className="delete-button" disabled={deletingRecord} onClick={() => void handleDelete()}>{deletingRecord ? "正在删除..." : "确认删除"}</button></div></div></Modal>}
    </section>
  );
}
