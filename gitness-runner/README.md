# gitness-runner

A light CI runner in Go, without any dependency. It speaks the GitLab runner protocol: it works with gitness and with a GitLab, and gitness also accepts the official `gitlab-runner`.

## Start it

Create a runner (project, group or administration > CI/CD > Runners, or `gitness runner create --type instance_type`) and give its token:

```shell
docker build --target runner --build-arg VERSION=1.0.0 -t gitness-runner:1.0.0 .

docker run -d --name gitness-runner --restart unless-stopped --stop-timeout 3700 \
  -e GITNESS_URL=https://git.example.com -e GITNESS_RUNNER_TOKEN=glrt-... \
  -v /var/run/docker.sock:/var/run/docker.sock -v gitness-runner-data:/data \
  gitness-runner:1.0.0
```

The same image runs next to each job, to fetch the sources, the cache and the artifacts: with the `docker` executor, it has to be on the Docker host under the name `GITNESS_RUNNER_HELPER_IMAGE`.

Without docker: `CGO_ENABLED=0 go build -ldflags "-X main.version=1.0.0" .`, then `GITNESS_RUNNER_EXECUTOR=shell ./gitness-runner`. The jobs then have the rights of the runner on the machine.

`SIGTERM` stops asking for jobs and waits for the running ones; a second one aborts them.

## Configure it

| Variable | Default | |
| --- | --- | --- |
| `GITNESS_URL` | `http://localhost:8080` | The server |
| `GITNESS_RUNNER_TOKEN` | | The token of the runner, `glrt-...` |
| `GITNESS_RUNNER_REGISTRATION_TOKEN` | | Registers a runner at the first start instead; its token is kept in the data directory |
| `GITNESS_RUNNER_NAME`, `_TAGS`, `_RUN_UNTAGGED`, `_LOCKED`, `_MAX_TIMEOUT` | the host name, none, `true` without tags, `false`, none | For this registration only |
| `GITNESS_RUNNER_CLONE_URL` | `GITNESS_URL` | The server as the containers of the jobs reach it |
| `GITNESS_RUNNER_DATA` | `~/.gitness-runner`, `/data` in the image | |
| `GITNESS_RUNNER_CONCURRENCY` | `1` | How many jobs at once |
| `GITNESS_RUNNER_CHECK_INTERVAL` | `3` | Seconds between two requests |
| `GITNESS_RUNNER_SHUTDOWN_TIMEOUT` | `3600` | Seconds given to the running jobs |
| `GITNESS_RUNNER_OUTPUT_LIMIT` | `4096` | KB of a log |
| `GITNESS_RUNNER_TLS_CA_FILE` | | The authority of the certificate of the server |
| `GITNESS_RUNNER_METRICS_ADDR` | `:9252` | `/metrics` (Prometheus) and `/health`, or `off` |
| `GITNESS_OTEL_ENDPOINT` | | OTLP over HTTP, e.g. `http://collector:4318` |
| `LOG_LEVEL`, `LOG_FORMAT` | `info`, `json` | or `text` |
| `GITNESS_RUNNER_EXECUTOR` | `docker` | `docker`, `shell` or `kubernetes` |
| `GITNESS_RUNNER_SHELL` | `bash` | Of the `shell` executor |
| `GITNESS_RUNNER_BUILDS_DIR` | `/builds`, `<data>/builds` with `shell` | |
| `GITNESS_RUNNER_CACHE_DIR` | a volume with `docker`, `<data>/cache` with `shell` | A directory of the host |

With `docker` and `kubernetes`:

| Variable | Default | |
| --- | --- | --- |
| `GITNESS_RUNNER_IMAGE` | `alpine:3.22` | Of the jobs without an `image` |
| `GITNESS_RUNNER_HELPER_IMAGE` | `gitness-runner:<version>` | |
| `GITNESS_RUNNER_PULL_POLICY` | `if-not-present` | `always`, `if-not-present`, `never`, or several to try in turn |
| `GITNESS_RUNNER_ALLOWED_PULL_POLICIES` | the previous one | What a job can ask for |
| `GITNESS_RUNNER_PRIVILEGED` | `false` | For docker in docker. The jobs are then root on the host |
| `GITNESS_RUNNER_MEMORY`, `_CPUS` | | Limits of a job, e.g. `2g`, `1.5` |
| `GITNESS_RUNNER_EXTRA_HOSTS` | | `name:ip,...` |
| `GITNESS_RUNNER_SERVICES_TIMEOUT` | `30` | Seconds to wait for the services |
| `DOCKER_HOST`, `DOCKER_CERT_PATH` | `unix:///var/run/docker.sock` | |
| `GITNESS_RUNNER_NETWORK` | one per job | An existing docker network |
| `GITNESS_RUNNER_VOLUMES` | | docker: `/host:/container[:ro],...` |

With `kubernetes`, in a cluster (its service account needs pods, pods/exec, pods/log and secrets) or from outside with a URL and a token:

| Variable | Default |
| --- | --- |
| `GITNESS_RUNNER_KUBERNETES_URL`, `_TOKEN`, `_CA_FILE` | those of the pod |
| `GITNESS_RUNNER_KUBERNETES_NAMESPACE` | that of the pod |
| `GITNESS_RUNNER_KUBERNETES_SERVICE_ACCOUNT` | |
| `GITNESS_RUNNER_KUBERNETES_CACHE_CLAIM` | a volume claim for the cache |
| `GITNESS_RUNNER_KUBERNETES_NODE_SELECTOR` | `key=value,...` |
| `GITNESS_RUNNER_KUBERNETES_POD_TIMEOUT` | `300` |

## Limits

* The cache stays on the runner (no object storage) and is never emptied.
* No `run:` steps, no job inputs, no web terminal, no secrets of a vault.
* With `kubernetes`, a job clones again each time, and a service is only waited for with `HEALTHCHECK_TCP_PORT`.

## Test it

```shell
go test ./...
docker build --target runner -t gitness-runner:latest . && GITNESS_RUNNER_TEST_DOCKER=docker go test ./internal/runner
```
