import type { Metadata } from "next";
import { Navigation } from "./_components/navigation";
import "./globals.css";

export const metadata: Metadata = {
  title: "GitHub Insight · 账户查询",
  description: "通过 GitHub Token 查询并管理账户信息",
};

export default function RootLayout({
  children,
}: Readonly<{
  children: React.ReactNode;
}>) {
  return (
    <html lang="zh-CN" className="h-full antialiased">
      <body>
        <div className="app-shell">
          <Navigation />
          <main className="main-content">{children}</main>
          <footer><span>© 2026 GitHub Insight</span><span>Made for developers · 数据由 GitHub API 提供</span></footer>
        </div>
      </body>
    </html>
  );
}
