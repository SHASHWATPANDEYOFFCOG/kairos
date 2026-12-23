import type { NextConfig } from "next";

// The dashboard talks to kairos-server through same-origin rewrites, so the
// HttpOnly refresh cookie stays first-party and no CORS policy is needed.
const api = process.env.KAIROS_API_URL ?? "http://localhost:8080";

const nextConfig: NextConfig = {
  cacheComponents: true,
  partialPrefetching: true,
  poweredByHeader: false,
  turbopack: {
    rules: {
      "*.css": {
        loaders: ["@tailwindcss/turbopack"],
        as: "*.css",
      },
    },
  },
  async rewrites() {
    return [
      { source: "/:service(kairos\\.v1\\.[A-Za-z]+)/:method", destination: `${api}/:service/:method` },
      { source: "/api/healthz", destination: `${api}/healthz` },
    ];
  },
};

export default nextConfig;
