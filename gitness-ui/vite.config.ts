import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";
import { pythonFiles } from "./tools/python-files.ts";

const api = process.env.GITNESS_API_URL || "http://localhost:8080";

// The paths which nginx also gives to the API (.docker/nginx/default.conf.template).
const toApi = [
  "^/(api|v1)/",
  "^/(?!-/ide/)(.*/)?uploads/([0-9a-f]{32}/|-/)",
  "^/(?!-/ide/).*\\.git/(info|git-upload-pack|git-receive-pack|gitlab-lfs)",
  "^/(?!-/ide/).*/-/(raw|archive)/",
  "^/(?!-/ide/).*/-/releases/.+/downloads/",
  "^/(?!-/ide/).*/-/jobs/\\d+/(artifacts/(download|raw|file)|raw)",
  "^/-/(health|liveness|readiness)$",
  "^/openapi.json$",
  "^/(sitemap.xml|robots.txt)$",
  "^/oauth/(token|token/info|revoke|introspect|userinfo|discovery/keys)$",
  "^/\\.well-known/(openid-configuration|oauth-authorization-server)$",
  "^/users/auth/saml/",
  "^/v2(/|$)",
  "^/jwt/auth",
  "^/\\.well-known/terraform.json$",
];

export default defineConfig({
  plugins: [react(), pythonFiles()],
  server: {
    port: Number(process.env.PORT) || 3000,
    proxy: Object.fromEntries(toApi.map((path) => [path, { target: api }])),
  },
  worker: { format: "es" },
  build: { outDir: "build", target: "es2022" },
});
