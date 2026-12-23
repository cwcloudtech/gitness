---
tags:
  - gitness
---

# Gitness

Gitness is a lighter, open source remake of GitLab Community Edition, in Go and React. It works on GitLab's own PostgreSQL database and files, with the same API, the same CI/CD and the same runners: it can take the place of an existing GitLab, at the same address.

The API, git over HTTP and SSH and the background jobs are one Go program, without Redis and without any other service than PostgreSQL.

## CWCloud instance

[gitness.cwcloud.tech](https://gitness.cwcloud.tech/explore) is the instance of CWCloud. Its public projects can be browsed without an account, starting with [the one of Gitness](https://gitness.cwcloud.tech/oss/gitness): its code, its issues and its pipelines.

## Install and run

* [Installation](./installation.md): Docker Compose or Kubernetes
* [Migrate a GitLab Omnibus to Gitness](./migrate-from-gitlab.md)
* [Configuration](./configuration.md): all the environment variables
* [Sign-in: MFA, Google, GitHub, Keycloak](./sign-in.md)
* [E-mails: CWCloud, Brevo, SendGrid, SMTP](./emails.md)
* [Run several instances of the API](./scaling.md)
* [Metrics, logs, traces and Discord](./observability.md)
* [Audit trail and IP addresses](./audit.md)

## Use

* [CI/CD](./ci-cd.md): `.gitness-ci.yml` or `.gitlab-ci.yml`, Auto DevOps
* [Runners](./runners.md): docker, shell, Kubernetes and the others
* [Command line](./cli.md)
* [API and webhooks](./api.md)
* [AI assistant and MCP server](./ai.md)
* [Search and keyboard shortcuts](./shortcuts.md)

## Know its limits

* [Differences with GitLab](./differences-with-gitlab.md)
