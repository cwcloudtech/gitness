---
title: "Tutorial: move from gitlab.com to your own Gitness"
sidebar_label: "Move from gitlab.com"
description: "Leave gitlab.com for a self-hosted Gitness: copy the groups and the projects, the CI/CD variables, and pair your GitLab runners again without reinstalling them."
tags:
  - gitness
  - GitLab
  - CI/CD
---

# Move from gitlab.com to your own Gitness

Your projects are on gitlab.com, and you want them on a server of yours. You can't have the database of gitlab.com, so you can't [take it over](./migrate-from-gitlab.md) as you would do with your own GitLab. But Gitness copies your groups through its API, and your own runners only have to be paired again: **nothing to reinstall**.

In this page, the group `acme` moves from `https://gitlab.com` to `https://git.example.com`.

| | What happens |
|---|---|
| Groups, projects, issues, merge requests, wikis, releases | [Copied](#1-copy-your-groups) |
| `.gitlab-ci.yml` | It works as it is, [with a few things to check](#4-check-your-gitlab-ciyml) |
| CI/CD variables | [Copied with a script](#2-copy-the-cicd-variables), or created again |
| Your own runners | [Paired again](#3-pair-your-runners-again) |
| The runners which gitlab.com lends you | They stay there: you need at least one runner of yours |
| Pipelines, packages, container images, webhooks, deploy keys | They stay on gitlab.com |

Before you begin, [install Gitness](./installation.md) and sign in as an administrator.

## 1. Copy your groups

On gitlab.com, create a personal access token with the scopes `read_api` and `read_repository`.

In Gitness: *Admin area > Synchronization > Add an instance*.

![gitlab.com as an instance to copy, with the group acme](/img/screenshots/en/gitlab-com-copy.webp)

**Give your group.** Without it, Gitness copies everything the token sees.

Then choose *Synchronize*. Nothing changes on gitlab.com, and your team can go on working there: you will [bring the last changes](#5-switch) at the end.

You aren't an administrator of gitlab.com, so its API doesn't give the e-mail addresses. The accounts of your colleagues wait for your approval in *Admin area > Users*. To avoid it, create them first, with the same username. [More about the accounts](./synchronize.md#the-accounts).

## 2. Copy the CI/CD variables

They aren't in the copy. If there are only a few, create them again in *Settings > CI/CD > Variables*, or keep the secrets [in Vault](./vault.md).

Otherwise, Gitness has the same API as GitLab, so a script can do it. It needs `jq`, `curl` 7.82 or later, and on each side a token of a maintainer: `read_api` on gitlab.com, `api` on Gitness.

```shell
export GITLAB_TOKEN=glpat-... GITNESS_TOKEN=glpat-...

curl -sS --fail --header "PRIVATE-TOKEN: $GITLAB_TOKEN" \
    "https://gitlab.com/api/v4/projects/acme%2Fshop/variables?per_page=100" \
  | jq -c '.[] | select(.value != null) | {key, value, variable_type, protected, masked, raw, environment_scope, description}' \
  | while read -r variable; do
      curl -sS --fail-with-body --header "PRIVATE-TOKEN: $GITNESS_TOKEN" --json "$variable" \
        "https://git.example.com/api/v4/projects/acme%2Fshop/variables" > /dev/null \
        || echo "Not copied: $(jq -r .key <<< "$variable")"
    done
```

For the variables of a group, write `groups/acme` in place of `projects/acme%2Fshop`, in both addresses.

:::note
The *masked and hidden* variables never leave gitlab.com: its API doesn't give their value. Create them again by hand.
:::

## 3. Pair your runners again

An official `gitlab-runner` speaks to Gitness as to a GitLab. You keep the program, the machine and the settings. Only the address and the token change: **the token of gitlab.com means nothing to Gitness**, so you need a new one.

### Create the runner in Gitness

Where you had it on gitlab.com: in a project or a group (*Settings > CI/CD > Runners*), or for the whole instance (*Admin area > Runners*). Choose *New runner*, then:

- give it **the same tags** as on gitlab.com, the ones of your `.gitlab-ci.yml`;
- tick *Run untagged jobs* if some jobs have no tag. On gitlab.com, the shared runners did them.

Gitness shows the token once:

![The token of the new runner, and the command which registers it](/img/screenshots/en/gitlab-com-runner.webp)

### Leave gitlab.com

On the machine of the runner, open `/etc/gitlab-runner/config.toml` and change **two lines**, `url` and `token`:

```toml
[[runners]]
  name = "build-1"
  url = "https://git.example.com"      # it was https://gitlab.com
  token = "glrt-..."                   # the one of Gitness
  executor = "docker"
  [runners.docker]
    image = "alpine:latest"
    volumes = ["/cache"]
```

Everything else stays: the executor, the volumes, `privileged`, the cache. The runner reads the file again by itself, within a few seconds and without a restart. Check it:

```shell
sudo gitlab-runner verify
```

It says `is valid`. The runner doesn't take the jobs of gitlab.com anymore. Delete it there too, in *Settings > CI/CD > Runners*.

### Or serve both for a while

A runner can work for several servers. Useful when your projects move one after the other. Add Gitness next to gitlab.com:

```shell
sudo gitlab-runner register --non-interactive --url https://git.example.com --token glrt-... \
  --name gitness --executor docker --docker-image alpine:latest
```

It adds a second block `[[runners]]` to the file, and the first one doesn't change. This block has the default settings: copy yours into it, such as `privileged`, `volumes` or the cache.

`concurrent`, at the top of the file, is the limit for both servers together.

Once everything has moved, remove the first one by its name:

```shell
sudo gitlab-runner unregister --name build-1
```

### With Docker or Kubernetes

| Your runner | What to do |
|---|---|
| In a container | The file is in the directory mounted on `/etc/gitlab-runner`. The commands are the same, after `docker exec gitlab-runner` |
| With the Helm chart of GitLab | Change `gitlabUrl` and `runnerToken` in your values, then `helm upgrade` |

The jobs must reach Gitness too, not only the runner: they clone from its address. If its certificate comes from your own authority, give it to the runner with `tls-ca-file` in the block.

You had no runner of your own? Install [the one of Gitness](./runners.md#start-it), which is lighter, or `gitlab-runner`.

## 4. Check your .gitlab-ci.yml

Most of the files work without any change. Look for these ones:

| In your file | With Gitness |
|---|---|
| `tags: [saas-linux-small-amd64]` and the other `saas-…` | They are the machines of gitlab.com. Remove the tag, or give it to your runner |
| `$CI_REGISTRY` | It works as it is once an owner has [created the registry](./registry.md) of the project or of its group. For another one, set its address in [`GITNESS_REGISTRY`](./configuration.md) |
| `registry.gitlab.com/acme/…` | These images stay on gitlab.com. Push them to your new registry before you close the group |
| A job `pages` | It works as it is once an owner has [chosen a bucket](./pages.md#bucket). The address of the website changes |
| `include: component: gitlab.com/…` | The components come from the same instance: copy their project too, and write `$CI_SERVER_FQDN` in place of `gitlab.com` |
| `include: project`, `trigger: project` | These projects must have moved too |
| Addresses written as `https://gitlab.com/…` | Prefer `$CI_SERVER_URL` and `$CI_PROJECT_URL` |

`include: template` works: Gitness has the templates of GitLab. The rest is in [the differences with GitLab](./differences-with-gitlab.md).

Then run a pipeline by hand on a project (*Build > Pipelines*). The copy doesn't start any.

## 5. Switch

1. Tell your team to stop pushing to gitlab.com.
2. *Admin area > Synchronization > Synchronize again*: it only brings what changed since the first copy.
3. On gitlab.com, archive the projects: they stay there, read-only.
4. Everyone adds their SSH key to Gitness, then changes the address of their clones:

```shell
git remote set-url origin git@git.example.com:acme/shop.git
```

To keep a public copy on gitlab.com, don't archive the project: a [mirror rule](./mirror-rules.md) pushes your branch there when its pipeline is green.

## When it fails

| What you see | What to do |
|---|---|
| `verify` says `is not valid` | The token isn't one of this server. Check that `url` and `token` were both changed, and copy the token again |
| The runner is *Never contacted* | The machine can't reach Gitness, or the program isn't running: `gitlab-runner status`, then its log |
| The jobs stay pending | No runner has their tags. Give them to your runner, or tick *Run untagged jobs* |
| The job starts, but can't clone | Its container doesn't reach the address of Gitness, or doesn't know its certificate |
| `x509: certificate signed by unknown authority` | Set `tls-ca-file` in the block of the runner |
| `not configured/enabled` about a job router, in the log | Nothing: [the jobs run](./runners.md#keep-your-gitlab-runners) |
