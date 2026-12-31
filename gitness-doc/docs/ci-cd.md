---
title: "CI/CD pipelines with your .gitlab-ci.yml"
sidebar_label: "CI/CD"
description: "Your existing .gitlab-ci.yml works as it is on Gitness: same keywords, same variables in the jobs, same runners as GitLab CI. What is supported, and how."
tags:
  - gitness
  - CI/CD
---

# CI/CD

The pipelines are written like those of GitLab CI: same keywords, same variables in the jobs, same runners. An existing `.gitlab-ci.yml` works as it is.

## The configuration file

Gitness takes the first of these that exists:

1. the file chosen in *Settings > CI/CD > General pipelines*: a path of the project (`ci/main.yml`), of another project (`ci.yml@group/project`, or `ci.yml@group/project:branch`), or an address;
2. `.gitness-ci.yml`;
3. `.gitlab-ci.yml`;
4. Auto DevOps, when it's on.

A `.gitness-ci.yml` next to the `.gitlab-ci.yml` lets you try Gitness without touching the pipelines of GitLab.

```yaml
stages: [build, test, deploy]

build:
  stage: build
  image: golang:1.26
  script: go build -o app .
  artifacts:
    paths: [app]
    expire_in: 1 week

test:
  stage: test
  image: golang:1.26
  script: go test ./...

deploy:
  stage: deploy
  script: ./deploy.sh
  environment:
    name: production
    url: https://app.example.com
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
```

*Build > Pipeline editor* checks a file before you commit it. `POST /projects/:id/ci/lint` does it by the API.

## What works

- `rules`, `only`/`except`, `workflow`, `needs`, `parallel` and `matrix`, `extends`, `!reference`, `default`, `retry`, `when`, `allow_failure`, `timeout`, `interruptible`, `resource_group`, `coverage`, `release`
- `include` of files, of other projects, of addresses and of GitLab's templates, with `inputs`
- `trigger`: child pipelines and pipelines of other projects, with `strategy: depend`
- artifacts, `dotenv` and JUnit reports, caches
- environments, `on_stop`, `auto_stop_in`, deployments
- `id_tokens`, to sign in to a cloud without a secret
- schedules, trigger tokens, protected, masked and file variables, by environment; a hidden one can be renamed without writing its value again
- pipelines of merge requests, and merging when the pipeline succeeds
- the older pipelines of a branch are canceled by a new commit, unless the project turns it off: `interruptible` and `workflow:auto_cancel` decide for the jobs which have started
- the jobs of `parallel` and `matrix` are one line of the graph, which opens with a click

## Deploy with GitOps

When a pipeline is all green, a [bump rule](./bump-rules.md) writes the version in the repository of the deployment, without any job.

## Mirror the repository

When a pipeline of a protected branch is all green, a [mirror rule](./mirror-rules.md) pushes its commit to another server, such as GitHub, without any job either. A project without any CI/CD is mirrored at each push.

## Secrets in Vault or OpenBao

A CI/CD variable can be [a path in HashiCorp Vault or OpenBao](./vault.md): the jobs of the protected branches and tags get the secret.

## Let an AI fix the failures {#ai-pipeline-fix}

When a pipeline fails, [AI pipeline fix](./ai.md#ai-pipeline-fix) hands its logs to a coding agent, which opens a merge request or repairs the machine.

## Publish a website {#pages}

A job named `pages` publishes the directory `public` of its artifacts: see [Pages](./pages.md).

## Auto DevOps

A project without any configuration file uses GitLab's Auto DevOps template, if Auto DevOps is on in the project, its group or the instance. Its jobs push images: they need a container registry. With [the one of Gitness](./registry.md), there is nothing to set. For another one, give its address in `GITNESS_REGISTRY`, and the variables `CI_REGISTRY_USER` and `CI_REGISTRY_PASSWORD`.

## Trust the id_tokens

The cloud which receives an `id_token` checks it with the public keys of Gitness:

| | |
|---|---|
| Issuer | `GITNESS_EXTERNAL_URL` |
| Configuration | `<GITNESS_EXTERNAL_URL>/.well-known/openid-configuration` |
| Keys | `<GITNESS_EXTERNAL_URL>/oauth/discovery/keys` |

After a migration, the signing key is the one of GitLab: the existing trusts keep working.

## What doesn't work

See [the differences with GitLab](./differences-with-gitlab.md#cicd).
