/** @type {import('next').NextConfig} */
const nextConfig = {
  reactStrictMode: true,
  // Standalone output keeps the Docker image small (see Dockerfile).
  output: "standalone",
  // Phase 2 re-label: nodes -> VPS, servers -> apps. The old page
  // components also redirect, as a fallback if these are ever removed.
  async redirects() {
    return [
      { source: "/dashboard/nodes", destination: "/dashboard/vps", permanent: false },
      { source: "/dashboard/servers", destination: "/dashboard/apps", permanent: false },
      {
        source: "/dashboard/servers/:id",
        destination: "/dashboard/apps/:id",
        permanent: false,
      },
    ];
  },
};

export default nextConfig;
