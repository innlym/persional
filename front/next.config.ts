import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  // Local development is commonly opened through the workspace IP or
  // 127.0.0.1. Next.js 16 blocks dev assets from non-localhost origins unless
  // they are explicitly allowed, which would leave the page unhydrated.
  allowedDevOrigins: ["127.0.0.1", "10.0.0.123"],
  // Emit the minimal Node.js server and traced dependencies used by the
  // Lambda container instead of shipping the complete development tree.
  output: "standalone",
  reactCompiler: true,
  poweredByHeader: false,
  // Lambda's deployment filesystem is read-only. Serve source images directly
  // and put an image CDN in front when transformation is needed.
  images: {
    unoptimized: true,
  },
};

export default nextConfig;
