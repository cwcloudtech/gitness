# Rules for the agents

Read [ARCHITECTURE.md](./ARCHITECTURE.md) first: the directories, the packages and the rules of the code.

## Before writing code

* The code, the comments, the commits and the documentation are in English, short and simple. The French is only in the translations.
* GitLab is the reference: same paths, same parameters, same answers under `/api/v4`. What GitLab doesn't have is under `/v1/`.
* Never copy anything from GitLab's `ee/` directory.
* No secret, no private host and nothing about a customer in the repository: it's public.

## What goes with a change

| When you change | Do this too |
| --- | --- |
| A route | Its line in `s.Add` and its schema in `gitness-api/internal/openapi/schemas.txt`: Swagger is made from them, and so are the types of the interface. `node tools/make-types.mjs`, in `gitness-ui`, writes them again |
| A route an assistant would use | `gitness-api/internal/assistant/api.skill.md`, which the assistant and the MCP server read |
| An action an administrator or a user would script | A command in `gitness-cli/cmd`. The MCP server of the CLI makes a tool of each command: nothing else to write. Add it to `TestRequests` |
| The database | A new migration, `gitness-db/migrations/V<n>__<name>.sql`. A published one never changes. Only tables starting with `gitness_`, never one of GitLab's. It must run from PostgreSQL 13 on, on a new database and on the one of a GitLab 19.x |
| An environment variable | A default value in `gitness-api/internal/config`, a line in `configuration.md`, and `helm` when the chart needs it |
| A text of the interface | `t("English text")`, and its translation in the 7 files of `gitness-ui/src/i18n`. `node tools/check-i18n.mjs`, in `gitness-ui`, finds the missing and the unused ones |
| Anything a user sees | The documentation, in English **and** in French |

A 5xx never tells its cause: the answer has a `cid`, the logs have the rest.

## The documentation

* `gitness-doc/docs/*.md` in English, `gitness-doc/i18n/fr/docusaurus-plugin-content-docs/current/*.md` in French: same files, same sections.
* The home page: `gitness-doc/src/pages/index.mdx` and `gitness-doc/i18n/fr/docusaurus-plugin-content-pages/index.mdx`.
* A new page goes in `gitness-doc/sidebars.js` and in the index of both `README.md`. With a React component, it has to be a `.mdx`.
* Each page begins with its own `title` (56 characters at most) and `description` (110 to 165) for the search engines, in both languages, and with a `sidebar_label`: the short name of the menu.
* `cd gitness-doc && npx docusaurus build` fails on a broken link or anchor: run it.
* Only write what was checked, and say what wasn't.

## Checks

```shell
cd gitness-api && go vet ./... && go test ./...
docker compose -f docker-compose-linter.yml run --rm linter
docker compose -f docker-compose-linter.yml run --rm gosec
```

The same in `gitness-cli` and `gitness-runner`. For the interface: `cd gitness-ui && node tools/make-types.mjs --check && npx tsc && node tools/check-i18n.mjs && npx vite build`.

The interface is in strict TypeScript: no `any` where a type is known, no `@ts-ignore`. A page takes the props of its list in `src/routes.ts` (`ProjectPage`, `GroupPage`, `OpenPage`, `SignedPage`), and a request says what it reads: `useApi<Issue[]>(…)`.

The tests of `internal/core` which need a database are skipped without `GITNESS_TEST_DATABASE_URL`, a PostgreSQL where the migrations have run: they work in a schema of their own.

* No "renders without crashing" test: a test checks a behaviour, a format or an algorithm.
* A migration or a query is tried on a real PostgreSQL 13. The interface is looked at in a browser, light and dark, wide and narrow.

## Version

Always raise the last number of the version (1.9.1 to 1.9.2), for a feature too, unless the maintainer asks for another one. Read `VERSION` again just before the bump, then change the four files together:

* `VERSION`
* `gitness-ui/package.json`
* `gitness-doc/package.json`
* `helm/Chart.yaml` (`appVersion`)

The bump is a commit of its own, the last one of the push: `Bump version to x.y.z`. The CI only delivers the images when `VERSION` changes in a push to `main`, and only those whose sources changed.

A tag `vx.y.z` releases the CLI and the runner: only when a maintainer asks for it. It also commits the Homebrew formula, `Formula/gitness.rb`, on `main`: never change it by hand, and fetch before the next commit.

## Commits

* On `main`, one subject per commit: `feat(api): …`, `fix(ui): …`, `docs: …`, `perf(cli): …`.
* No `Co-Authored-By` line, no "Generated with", no mention of an AI.
* Stage the files by their names, never `git add -A`: other sessions may work in the same directory.
* Never force a push, never rewrite what is pushed.
* Push only when a maintainer asks for it.
