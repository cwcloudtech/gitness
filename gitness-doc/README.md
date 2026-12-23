# gitness-doc

The documentation of gitness, a [Docusaurus](https://docusaurus.io) site. The home page is `src/pages/index.mdx` (its screenshots are in `static/img/screenshots`), the other pages are in [docs](./docs/README.md). Their French translations are in `i18n/fr/docusaurus-plugin-content-pages` and `i18n/fr/docusaurus-plugin-content-docs/current`.

```shell
pnpm install --frozen-lockfile
pnpm start               # English, http://localhost:3000
pnpm start --locale fr   # French
pnpm build               # both, in build/
```

The contact form calls the `contactreq` API of [CWCloud](https://www.cwcloud.tech). Its settings are in `static/config.js`, where `envsubst` has to replace `${CWCLOUD_API_URL}` and `${CWCLOUD_CONTACT_FORM_ID}` when the site is served: without them, the page says that the form isn't configured.
