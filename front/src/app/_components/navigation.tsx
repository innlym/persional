"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { useEffect, useState } from "react";
import { apiRequest, RECORD_COUNT_EVENT, UserProfile } from "../_lib/github";
import { Icon } from "./icon";

export function Navigation() {
  const pathname = usePathname();
  const [recordCount, setRecordCount] = useState(0);

  useEffect(() => {
    const updateCount = (event: Event) => setRecordCount((event as CustomEvent<number>).detail);
    window.addEventListener(RECORD_COUNT_EVENT, updateCount);
    return () => window.removeEventListener(RECORD_COUNT_EVENT, updateCount);
  }, []);

  useEffect(() => {
    if (!pathname.startsWith("/records")) return;
    let active = true;
    apiRequest<{ users: UserProfile[] }>("/api/users")
      .then((data) => { if (active) setRecordCount(data.users.length); })
      .catch(() => undefined);
    return () => { active = false; };
  }, [pathname]);

  return (
    <header className="topbar">
      <Link className="brand" href="/"><span className="brand-mark"><Icon name="github" size={25}/></span><span>GitHub <b>Insight</b></span></Link>
      <nav className="tabs" aria-label="主导航">
        <Link className={pathname === "/" ? "active" : ""} href="/"><Icon name="home" size={17}/>首页</Link>
        <Link className={pathname.startsWith("/records") ? "active" : ""} href="/records"><Icon name="history" size={17}/>查询记录{recordCount > 0 && <span className="count">{recordCount}</span>}</Link>
      </nav>
      <div className="status"><span/>服务已连接</div>
    </header>
  );
}
