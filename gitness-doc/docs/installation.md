---
title: "Install Gitness with Docker Compose or Kubernetes"
sidebar_label: "Install Gitness"
description: "Install Gitness, a self-hosted and lighter GitLab, with Docker Compose, on Kubernetes with Helm or on CWCloud. Add a runner, then upgrade it."
tags:
  - gitness
  - docker
  - kubernetes
  - cwcloud
---

# Install Gitness

:::info
You already have a GitLab? Follow [the migration tutorial](./migrate-from-gitlab.md) instead.
:::

## With Docker Compose

```shell
git clone https://gitness.cwcloud.tech/oss/gitness.git
cd gitness
```

Create a `.env` file. The variables which are not there have [a default value](./configuration.md):

```shell
# openssl rand -hex 64: it encrypts the tokens and the CI variables, never lose it
GITNESS_DB_KEY_BASE=<a long random key>

GITNESS_EXTERNAL_URL=https://git.example.com
GITNESS_SSH_PUBLIC_PORT=2222

GITNESS_ADMIN_USERNAME=admin
GITNESS_ADMIN_EMAIL=you@example.com
GITNESS_ADMIN_PASSWORD=<a password>
POSTGRES_PASSWORD=<another password>
```

With the published images:

```shell
docker compose pull
docker compose up -d --no-build
```

Or with images built from the sources:

```shell
docker compose up -d --build
```

| Service | What it does | Port |
|---|---|---|
| `db` | PostgreSQL 17 | |
| `flyway` | Creates and upgrades the tables, then stops | |
| `api` | API, git over HTTP and SSH, background jobs | 8080, and 2222 for SSH |
| `ui` | The interface, which forwards everything else to the API | 3000 |

Sign in on the port 3000 with `admin` and your password. The interface listens in HTTP: put your usual reverse proxy in front of it for HTTPS, and give its address in `GITNESS_TRUSTED_PROXY` so that the logs have the real address of the visitors. The administrators have an *Admin area* entry at the end of the sidebar, on every page.

### Add a runner

Create a runner in *Admin area > Runners > New runner*, write its token in `.env`, then start it:

```shell
GITNESS_RUNNER_TOKEN=glrt-...
```

```shell
docker compose --profile runner up -d
```

:::warning
This runner uses the Docker socket of the machine: whoever writes a pipeline can take control of it. Put the runner on another machine if you don't trust everyone. See [the runners](./runners.md).
:::

### Choose the images

The published images are in the public registry `rg.fr-par.scw.cloud/gitness-rricsn`: `gitness-api`, `gitness-ui`, `gitness-runner` and `gitness-doc` (this site). Without anything in `.env`, the tag is `latest`. To stay on a version, or to use your own registry:

```shell
CI_REGISTRY=rg.fr-par.scw.cloud/gitness-rricsn
GITNESS_API_VERSION=0.0.2
GITNESS_UI_VERSION=0.0.2
GITNESS_RUNNER_VERSION=0.0.2
```

Each image has its own version, because only the ones which change are published. The migrations are in the image of the API: they always go with its version.

To upgrade, run the two commands `pull` and `up` again.

## On Kubernetes

The Helm chart is in the `helm` directory:

```yaml
# values-prod.yaml
image:
  repository: rg.fr-par.scw.cloud/gitness-rricsn
external_url: https://git.example.com
api:
  tag: 0.0.1
  db_key_base: <a long random key>
  admin:
    username: admin
    email: you@example.com
    password: <a password>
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
- `storage.s3.bucket`, with its `endpoint`, `region`, `access_key` and `secret_key`, puts the files in an [object storage](./configuration.md#object-storage). The repositories stay on the volume.
- `runner.enabled: true` and `runner.token` run the jobs in pods of the same namespace.

## The room on the disk

Beside the data, each instance of the API keeps copies of the [scion projects](./scion.md#the-copy-on-the-disk) in its temporary directory, to answer faster:

| | At most | Variable |
|---|---|---|
| Packs read from a bucket | 2 GB | `GITNESS_SCION_CACHE_MB` |
| Files compressed for the scion clients | 1 GB | `GITNESS_SCION_ZSTD_CACHE_MB` |

So plan **3 GB for each instance** when scion projects are in a bucket, and 1 GB when they are on the disk. Without any scion project, nothing is written there. [Both sizes can be changed](./configuration.md#scion), and `0` keeps nothing.

On Kubernetes, it's the ephemeral storage of the pod. If you limit it in `api.resources`, leave more than these 3 GB: a pod which goes over its limit is evicted.

## On CWCloud

On [CWCloud](https://console.cwcloud.tech), Gitness is an environment of the [deployment as a service (DaaS)](https://www.cwcloud.tech/docs/tutorials/daas): the machine, its domain name and the deployment are made for you.

1. On the dashboard of the console, choose **gitness** in *Available environments*.
2. Give a name to the instance, then choose its git project, its size, its availability zone and its DNS zone.

Or with the [command line of CWCloud](https://www.cwcloud.tech/docs/tutorials/cli/public):

```shell
cwc instance create -n my-gitness -e gitness -t <instance_type> -p <project_name> -z <zone>
```

The instance stays yours: its deployment scripts are in your git project, and each change you push there is deployed by its pipeline.

## Upgrade

Get the new version, then start again: the migrations run before the API starts.

```shell
git pull
docker compose up -d --build
```

## Back up

The API writes a backup of the repositories, the uploads, the LFS objects, the database and the secrets: see [Back up and restore](./backup.md).
