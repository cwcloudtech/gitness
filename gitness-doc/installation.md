---
tags:
  - gitness
  - docker
  - kubernetes
---

# Install Gitness

:::info
You already have a GitLab? Follow [the migration tutorial](./migrate-from-gitlab.md) instead.
:::

## With Docker Compose

```shell
git clone https://gitlab.cwcloud.tech/oss/gitness.git
cd gitness
```

Create a `.env` file. The variables which are not there have [a default value](./configuration.md):

```shell
# openssl rand -hex 64: it encrypts the tokens and the CI variables, never lose it
GITNESS_DB_KEY_BASE=<a long random key>

GITNESS_EXTERNAL_URL=https://git.example.com
GITNESS_SSH_PUBLIC_PORT=2222

GITNESS_ROOT_EMAIL=you@example.com
GITNESS_ROOT_PASSWORD=<a password>
POSTGRES_PASSWORD=<another password>
```

```shell
docker compose up -d --build
```

| Service | What it does | Port |
|---|---|---|
| `db` | PostgreSQL 17 | |
| `flyway` | Creates and upgrades the tables, then stops | |
| `api` | API, git over HTTP and SSH, background jobs | 8080, and 2222 for SSH |
| `ui` | The interface, which forwards everything else to the API | 3000 |

Sign in on the port 3000 with `root` and your password. The interface listens in HTTP: put your usual reverse proxy in front of it for HTTPS, and give its address in `GITNESS_TRUSTED_PROXY` so that the logs have the real address of the visitors.

### Add a runner

Create a runner in *Admin > CI/CD > Runners > New runner*, write its token in `.env`, then start it:

```shell
GITNESS_RUNNER_TOKEN=glrt-...
```

```shell
docker compose --profile runner up -d --build
```

:::warning
This runner uses the Docker socket of the machine: whoever writes a pipeline can take control of it. Put the runner on another machine if you don't trust everyone. See [the runners](./runners.md).
:::

### With the published images

`docker-compose-live.yml` runs the images of a registry instead of building them, with your own PostgreSQL. Each image has its own version, because only the images which change are published:

```shell
CI_REGISTRY=registry.example.com/gitness
GITNESS_API_VERSION=0.0.1
GITNESS_UI_VERSION=0.0.1
POSTGRES_HOST=db.example.com
```

```shell
docker compose -f docker-compose-live.yml up -d
```

## On Kubernetes

The Helm chart is in the `helm` directory:

```yaml
# values-prod.yaml
image:
  repository: registry.example.com/gitness
external_url: https://git.example.com
api:
  tag: 0.0.1
  db_key_base: <a long random key>
  root_password: <a password>
  ssh:
    type: LoadBalancer
ui:
  tag: 0.0.1
  trusted_proxy: 10.0.0.0/8
db:
  password: <a password>
ingress:
  enabled: true
  class: nginx
  host: git.example.com
  tls_secret: git-tls
```

```shell
helm upgrade --install gitness ./helm -n gitness --create-namespace -f values-prod.yaml
```

- `db.enabled: false` and `db.host` use your own PostgreSQL, from the version 13.
- `storage.existing_claim` mounts an existing volume. Several replicas of the API need a `ReadWriteMany` volume, see [several instances](./scaling.md).
- `runner.enabled: true` and `runner.token` run the jobs in pods of the same namespace.

## Upgrade

Get the new version, then start again: the migrations run before the API starts.

```shell
git pull
docker compose up -d --build
```

## Back up

Three things are needed to restore an instance:

- a dump of the database (`pg_dump -Fc`);
- the volume `gitness-data`, or the directory of `GITNESS_DATA`;
- `GITNESS_DB_KEY_BASE`. Without it, the tokens and the CI variables can't be read anymore.
