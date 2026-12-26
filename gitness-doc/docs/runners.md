---
title: "CI/CD runners: Docker, Kubernetes, shell and more"
sidebar_label: "Runners"
description: "Install the light CI runner of Gitness, written in Go, or keep your gitlab-runner. Executors for Docker, Kubernetes, shell, SSH, autoscaling and more."
tags:
  - gitness
  - CI/CD
---

# Runners

A light CI runner in Go. It speaks the GitLab runner protocol: it works with gitness and with a GitLab, and gitness also accepts the official `gitlab-runner`.

## Start it

Create a runner (project, group or administration > CI/CD > Runners, or `gitness runner create --type instance_type`) and give its token:

```shell
docker run -d --name gitness-runner --restart unless-stopped --stop-timeout 3700 \
  -e GITNESS_URL=https://git.example.com -e GITNESS_RUNNER_TOKEN=glrt-... \
  -v /var/run/docker.sock:/var/run/docker.sock -v gitness-runner-data:/data \
  rg.fr-par.scw.cloud/gitness-rricsn/gitness-runner:latest
```

The same image runs next to each job, to fetch the sources, the cache and the artifacts.

### On a machine, with a package

A release has a `.deb` and a `.rpm` (amd64, arm64, 386, armv6), for the `shell` executor by default:

```shell
apt install ./gitness-runner_1.0.0_linux_amd64.deb     # or: dnf install ./gitness-runner_1.0.0_linux_amd64.rpm
vi /etc/gitness-runner/gitness-runner.env              # GITNESS_URL and GITNESS_RUNNER_TOKEN
systemctl enable --now gitness-runner
journalctl -u gitness-runner -f
```

The service runs as the user `gitness-runner`, whose home, `/var/lib/gitness-runner`, has the sources and the caches. It doesn't start without a token. An upgrade keeps the configuration, and restarts the service once the running jobs are done.

### With the binary alone

`gitness-runner-<system>-<architecture>` of a release (Linux, macOS, Windows), or `CGO_ENABLED=0 go build -ldflags "-X main.version=1.0.0" .`, then `GITNESS_RUNNER_EXECUTOR=shell ./gitness-runner`. The jobs of the `shell` executor have the rights of the runner on the machine, which needs git (and git-lfs).

`SIGTERM` stops asking for jobs and waits for the running ones; a second one aborts them.

| Command | |
| --- | --- |
| `gitness-runner` | Takes jobs and runs them |
| `gitness-runner version` | The version |
| `gitness-runner help` | |
| `gitness-runner helper` | A stage of a job, for the runner itself |

## Follow and assign them

*Administration > CI/CD > Runners* filters the runners by text, tags, type, status, pause, version and creator. Each runner shows the jobs that it does now, with their pipeline and their project. In the pages of a project or of a group, you only see the jobs of the projects where you are at least a reporter.

The administrators and the owners of the group or project of a runner have a page for it, with its state, its settings and its jobs. The page of a job leads to it. For the owners of the project, each tag of a job leads to the runners with this tag which the project may use.

*Edit* gives a project runner to other projects, or takes it from them, and the same for a group runner and other groups. It needs the maintainer role on both projects, or the owner role on both groups, and only an administrator can do it for a locked runner. A runner keeps at least one project or group, and an instance runner works for everyone.

GitLab only knows one group per runner: leave each runner in one group if you plan to go back to it.

## Executors

| `GITNESS_RUNNER_EXECUTOR` | Where the jobs run |
| --- | --- |
| `docker` (default) | In containers, with `image` and `services` |
| `docker-windows` | The same in Windows containers, with PowerShell |
| `docker-autoscaler` | In the containers of machines created on demand |
| `kubernetes` | In pods, with `image` and `services` |
| `shell` | On the machine of the runner |
| `ssh` | On another machine |
| `instance` | On machines created on demand |
| `virtualbox`, `parallels` | In a virtual machine cloned from yours |
| `custom` | Wherever your programs say, as with the custom executor of GitLab |

A process is one runner with one executor: start several of them for several runners, each with its own `GITNESS_RUNNER_DATA`.

What was tested: `docker`, `shell`, `ssh`, `custom`, `kubernetes` (on kind) and `docker-autoscaler` with real jobs, `instance` with containers as machines. **`virtualbox` and `parallels` were only tested with fake `VBoxManage` and `prlctl` programs, and `docker-windows` not at all.**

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
| `GITNESS_RUNNER_EXECUTOR` | `docker` | See above |
| `GITNESS_RUNNER_SHELL` | `bash`, `powershell` on Windows | Of the `shell` and `custom` executors. `pwsh` and `powershell` give PowerShell scripts to all the executors |
| `GITNESS_RUNNER_BUILDS_DIR` | `/builds`, `<data>/builds` with `shell`, `C:/builds` with `docker-windows`, else `/var/tmp/gitness-runner/builds` | |
| `GITNESS_RUNNER_CACHE_DIR` | a volume with containers, `<data>/cache` with `shell`, else `/var/tmp/gitness-runner/cache` | A directory where the jobs run |
| `GITNESS_RUNNER_ENVIRONMENT` | | Variables given to each job, `{"NAME": "value"}`. Those of the job win |
| `GITNESS_RUNNER_PRE_GET_SOURCES_SCRIPT` | | Commands before getting the sources |
| `GITNESS_RUNNER_PRE_BUILD_SCRIPT`, `GITNESS_RUNNER_POST_BUILD_SCRIPT` | | Commands before and after the script |

With `docker`, `docker-windows`, `docker-autoscaler` and `kubernetes`:

| Variable | Default | |
| --- | --- | --- |
| `GITNESS_RUNNER_IMAGE` | `alpine:3.22` | Of the jobs without an `image` |
| `GITNESS_RUNNER_HELPER_IMAGE` | the published image itself, else `gitness-runner:<version>` | The image next to each job, of the executors with containers. To set with a package or a binary: `<registry>/gitness-runner:<version>` |
| `GITNESS_RUNNER_PULL_POLICY` | `if-not-present` | `always`, `if-not-present`, `never`, or several to try in turn |
| `GITNESS_RUNNER_ALLOWED_PULL_POLICIES` | the previous one | What a job can ask for |
| `GITNESS_RUNNER_PRIVILEGED` | `false` | For docker in docker. The jobs are then root on the host |
| `GITNESS_RUNNER_MEMORY`, `_CPUS` | | Limits of a job, e.g. `2g`, `1.5` |
| `GITNESS_RUNNER_ALLOWED_IMAGES`, `GITNESS_RUNNER_ALLOWED_SERVICES` | everything | Patterns: `registry.example.com/**,ruby:*` |
| `GITNESS_RUNNER_EXTRA_HOSTS` | | `name:ip,...` |
| `GITNESS_RUNNER_SERVICES_TIMEOUT` | `30` | Seconds to wait for the services |
| `DOCKER_HOST`, `DOCKER_CERT_PATH` | `unix:///var/run/docker.sock`, `npipe:////./pipe/docker_engine` on Windows | |
| `GITNESS_RUNNER_NETWORK` | one per job | An existing docker network |
| `GITNESS_RUNNER_VOLUMES` | | `/host:/container[:ro],...`, or `/container` for a volume |
| `GITNESS_RUNNER_DOCKER_HOST_CONFIG` | | The other options of docker, merged in the `HostConfig` of its API: `{"CapAdd": ["NET_ADMIN"], "ShmSize": 1073741824, "Dns": ["10.0.0.2"]}` |

`docker-windows` needs a helper image for Windows, with git and `gitness-runner.exe` in the `PATH`: none is published.

### kubernetes

The cluster is the one of `GITNESS_RUNNER_KUBERNETES_URL`, else of `GITNESS_RUNNER_KUBERNETES_KUBECONFIG`, else the one the runner is in, else the one of `kubectl` (`KUBECONFIG`, `~/.kube/config`). The runner has to create and delete pods and secrets, and to use pods/exec and pods/log.

| Variable, after `GITNESS_RUNNER_KUBERNETES_` | Default | |
| --- | --- | --- |
| `URL`, `TOKEN`, `CA_FILE` | | |
| `KUBECONFIG`, `CONTEXT` | , the current one | With certificates, a token or a program (`exec`) |
| `NAMESPACE` | that of the pod or of the context, else `default` | |
| `SERVICE_ACCOUNT` | | Without it, the jobs have no token of the cluster |
| `CPU_REQUEST`, `CPU_LIMIT`, `MEMORY_REQUEST`, `MEMORY_LIMIT`, `EPHEMERAL_STORAGE_REQUEST`, `EPHEMERAL_STORAGE_LIMIT` | `GITNESS_RUNNER_CPUS` and `_MEMORY` for the limits | Of the job. With `SERVICE_` or `HELPER_` before: of the services, of the helper |
| `<one of these>_OVERWRITE_MAX_ALLOWED` | | The most that a job can ask for with its variable `KUBERNETES_<one of these>` |
| `NODE_SELECTOR` | | `key=value,...` |
| `TOLERATIONS` | | `key=value:effect,...`, the value and the effect being optional |
| `PULL_SECRETS` | | Names of secrets |
| `CACHE_CLAIM` | | A volume claim for the cache |
| `RUNTIME_CLASS`, `PRIORITY_CLASS` | | |
| `POD_LABELS`, `POD_ANNOTATIONS` | | `key=value,...` |
| `POD_SPEC` | | JSON merged in the spec of the pods, for the rest: `{"affinity": {...}, "containers": [{"name": "build", "securityContext": {...}}]}`. The containers are `build`, `helper` and `service-<n>` |
| `POD_TIMEOUT` | `300` | Seconds |
| `NAMESPACE_OVERWRITE_ALLOWED`, `SERVICE_ACCOUNT_OVERWRITE_ALLOWED`, `NODE_SELECTOR_OVERWRITE_ALLOWED` | | Regular expressions of what a job can ask for with `KUBERNETES_NAMESPACE_OVERWRITE`, `KUBERNETES_SERVICE_ACCOUNT_OVERWRITE` and `KUBERNETES_NODE_SELECTOR_<name>` |

### ssh

| Variable, after `GITNESS_RUNNER_SSH_` | Default | |
| --- | --- | --- |
| `HOST`, `PORT`, `USER` | , `22`, `root` | |
| `IDENTITY_FILE`, `PASSWORD` | | A private key without a passphrase, or a password |
| `KNOWN_HOSTS_FILE` | `~/.ssh/known_hosts` | |
| `DISABLE_STRICT_HOST_KEY_CHECKING` | `false` | Accepts any machine: only for the ones that were just created |
| `TIMEOUT` | `180` | Seconds to wait for a machine that starts |

The machine is a Unix with git. The runner copies itself there, in `~/.gitness-runner/bin`. For another platform, put the binary of the release in `GITNESS_RUNNER_HELPER_DIR` (`/usr/share/gitness-runner`), e.g. `gitness-runner-linux-arm64`. Without it, the jobs only get their sources: no LFS, caches nor artifacts.

These variables are those of `instance`, `docker-autoscaler`, `virtualbox` and `parallels` too.

### instance and docker-autoscaler

The runner creates and removes the machines with your commands (`sh -c`), whatever they call: the command line of a cloud, Terraform, `docker-machine`... The plugins of GitLab (fleeting) aren't supported. The name of the machine is in `GITNESS_INSTANCE_NAME`, and its address in `GITNESS_INSTANCE_ADDRESS`.

| Variable, after `GITNESS_RUNNER_INSTANCE_` | Default | |
| --- | --- | --- |
| `CREATE_COMMAND` | | Creates a machine. The last word that it prints is the address, `host` or `host:port` |
| `REMOVE_COMMAND` | | Removes it |
| `LIST_COMMAND` | | Prints a name per line, and the address if it's needed to remove the machine. At its start, the runner removes the machines that it left |
| `READY_COMMAND` | | Run on the machine until it succeeds, e.g. `docker info` |
| `MAX`, `CAPACITY` | `1`, `1` | How many machines, and how many jobs at once on each |
| `MAX_USE` | `1` | How many jobs before a machine is removed, `0` for no limit |
| `IDLE`, `IDLE_TIME` | `0`, `300` | How many machines wait for the jobs, and the seconds before the others are removed |
| `ACQUIRE_TIMEOUT` | `900` | Seconds to get a machine |
| `REMOVE_ON_SHUTDOWN` | `true` | |

`GITNESS_RUNNER_CONCURRENCY` is at most `MAX` x `CAPACITY`. With `docker-autoscaler`, the SSH user has to be allowed to use `/var/run/docker.sock`.

```shell
GITNESS_RUNNER_EXECUTOR=docker-autoscaler
GITNESS_RUNNER_INSTANCE_CREATE_COMMAND='my-cloud create "$GITNESS_INSTANCE_NAME" --image docker >&2 && my-cloud ip "$GITNESS_INSTANCE_NAME"'
GITNESS_RUNNER_INSTANCE_REMOVE_COMMAND='my-cloud delete "$GITNESS_INSTANCE_NAME"'
GITNESS_RUNNER_INSTANCE_LIST_COMMAND='my-cloud list --names'
```

### virtualbox and parallels

Your virtual machine has an SSH server, git, and the user of `GITNESS_RUNNER_SSH_USER`. A clone is made for each concurrent job, and goes back to its first snapshot before each job.

| Variable, after `GITNESS_RUNNER_VM_` | Default | |
| --- | --- | --- |
| `BASE_NAME` | | Your machine |
| `DISABLE_SNAPSHOTS` | `false` | A new clone for each job |
| `BASE_SNAPSHOT`, `BASE_FOLDER`, `START_TYPE` | the current snapshot, , `headless` | virtualbox |
| `TEMPLATE_NAME`, `TIME_SERVER` | `<base>-template`, `time.apple.com` | parallels |

### custom

The drivers written for the custom executor of `gitlab-runner` have the same arguments, stages, `CUSTOM_ENV_*` variables, files and exit codes.

| Variable, after `GITNESS_RUNNER_CUSTOM_` | Default | |
| --- | --- | --- |
| `RUN_EXEC` | | Runs a script: its path, then the name of the stage |
| `CONFIG_EXEC`, `PREPARE_EXEC`, `CLEANUP_EXEC` | | Optional |
| `CONFIG_ARGS`, `PREPARE_ARGS`, `RUN_ARGS`, `CLEANUP_ARGS` | | Words, or a JSON list |
| `CONFIG_EXEC_TIMEOUT`, `PREPARE_EXEC_TIMEOUT`, `CLEANUP_EXEC_TIMEOUT` | `3600` | Seconds |
| `GRACEFUL_KILL_TIMEOUT` | `600` | Seconds between the signals `TERM` and `KILL` when a job is stopped |

The stages other than the scripts need `gitness-runner` where they run: without it, the jobs only get their sources.

## Limits

* The cache stays on the runner (no object storage) and is never emptied.
* No `run:` steps, no job inputs, no web terminal, no secrets of a vault.
* With `kubernetes`, a job clones again each time, and a service is only waited for with `HEALTHCHECK_TCP_PORT`.
* On Windows, the runner isn't a service by itself.

## Keep your GitLab runners

An official `gitlab-runner` works with Gitness without any change: same registration, same token, same address. After [a migration](./migrate-from-gitlab.md), the existing runners go on by themselves. The ones of another server, such as gitlab.com, only need [a new address and a new token](./move-from-gitlab-com.md#3-pair-your-runners-again).

There is no job router: a `gitlab-runner` whose flag `FF_USE_JOB_ROUTER` is on is told so (`501` on `/runners/router/discovery`), writes *not configured/enabled* in its log, and asks for its jobs as usual. Remove the flag to silence this line.
