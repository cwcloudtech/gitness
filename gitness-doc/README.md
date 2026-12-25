# gitness-doc

The documentation of gitness, a [Docusaurus](https://docusaurus.io) site. The home page is `src/pages/index.mdx` (its screenshots are in `static/img/screenshots`), the other pages are in [docs](./docs/README.md). Their French translations are in `i18n/fr/docusaurus-plugin-content-pages` and `i18n/fr/docusaurus-plugin-content-docs/current`.

```shell
pnpm install --frozen-lockfile
pnpm start               # English, http://localhost:3000
pnpm start --locale fr   # French
pnpm build               # both, in build/
```

## The image

`gitness-doc` serves the site with nginx, on the port 80. From the root of the repository: `docker compose --profile doc up -d`, then http://localhost:3001.

| Variable | Default | |
|---|---|---|
| `GITNESS_DOC_URL` | `http://localhost:3001` | Public address, for the search engines and the previews of links |
| `GITNESS_OPENAPI_URL` | `https://gitness.cwcloud.tech/openapi.json` | OpenAPI document of the page *RESTful API*. The browser reads it: its server must allow the address of the site (CORS), which gitness does |
| `CWCLOUD_API_URL` | `https://api.cwcloud.tech` | API of [CWCloud](https://www.cwcloud.tech), which receives the contact form (`contactreq`) |
| `CWCLOUD_CONTACT_FORM_ID` | | Id of the form. Without it, the page says that the form isn't configured |

They are written in the site when the container starts (`nginx/30-gitness-doc.sh`).
