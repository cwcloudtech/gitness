# gitness

A lighter, open source remake of GitLab CE in Go and React. It works on GitLab's own PostgreSQL database and files, with the same API, the same CI/CD and the same runners.

## Documentation

The whole documentation is in [gitness-doc](./gitness-doc/docs/README.md), in English and in French. It's a Docusaurus site: online on https://www.gitness.tech, or [with its image](./gitness-doc/README.md). To take over an existing GitLab, read [Migrate a GitLab Omnibus to Gitness](./gitness-doc/docs/migrate-from-gitlab.md).

The repository, hosted on Gitness: [gitness.cwcloud.tech/oss/gitness](https://gitness.cwcloud.tech/oss/gitness).

## Getting started

With the published images:

```shell
docker compose pull
docker compose up -d --no-build
```

Or from the sources:

```shell
docker compose up -d --build
```

Then open http://localhost:3000. The account of the first administrator is in [.env.example](./.env.example): change it, and `GITNESS_DB_KEY_BASE`, in a `.env` file before any real use.

## Content

| Directory | |
|---|---|
| `gitness-api` | API, git over HTTP and SSH, background jobs, in one Go binary |
| `gitness-ui` | Interface (React) |
| `gitness-runner` | CI/CD runner (Go) |
| `gitness-cli` | Command line, with an MCP server and an agent (Go) |
| `gitness-db` | Flyway migrations |
| `gitness-doc` | Documentation (Docusaurus, English and French) |

## Licence

[MIT](./LICENSE). The database schema comes from GitLab CE, see [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md).
