---
title: "Documentation of Gitness, the lighter GitLab"
sidebar_label: "Gitness"
description: "Install, configure and use Gitness, an open source and lighter remake of GitLab CE in Go and React: same database, same API, same CI/CD, same runners."
tags:
  - gitness
---

# Gitness

Gitness is a lighter, open source remake of GitLab Community Edition, in Go and React. It works on GitLab's own PostgreSQL database and files, with the same API, the same CI/CD and the same runners: it can take the place of an existing GitLab, at the same address.

The API, git over HTTP and SSH and the background jobs are one Go program, without Redis and without any other service than PostgreSQL.

## Gitness repository

[gitness.cwcloud.tech/oss/gitness](https://gitness.cwcloud.tech/oss/gitness): the code, the issues and the pipelines of Gitness, hosted on Gitness. They can be browsed without an account.

## Install and run

* [Installation](./installation.md): Docker Compose, Kubernetes, or [an instance on CWCloud](./installation.md#on-cwcloud)
* [Migrate a GitLab Omnibus to Gitness](./migrate-from-gitlab.md)
* [Configuration](./configuration.md): all the environment variables
* [Sign-in: MFA, Google, GitHub, Keycloak, SAML](./sign-in.md)
* [Identity provider](./identity-provider.md): sign in to your other tools with Gitness, over OpenID Connect, OAuth2 or SAML
* [E-mails: CWCloud, Brevo, SendGrid, SMTP](./emails.md)
* [Appearance: default theme, logos and CSS](./appearance.md)
* [Run several instances of the API](./scaling.md)
* [Metrics, logs, traces and chats](./observability.md)
* [Audit trail and IP addresses](./audit.md)
* [Back up and restore](./backup.md)

## Use

* [Epics and roadmap](./epics.md): the issues of several projects in one goal, over time
* [CI/CD](./ci-cd.md): `.gitness-ci.yml` or `.gitlab-ci.yml`, Auto DevOps
* [Pages](./pages.md): the websites which the jobs publish, in a bucket
* [Runners](./runners.md): docker, shell, Kubernetes and the others
* [Command line](./cli.md)
* [API and webhooks](./api.md)
* [RESTful API](./rest-api.mdx)
* [AI assistant and MCP server](./ai.md)
* [Skills of the AI agents](./skills.md)
* [Search and keyboard shortcuts](./shortcuts.md)
* [Web IDE](./web-ide.md)

## Tutorials

* [Move from gitlab.com](./move-from-gitlab-com.md): your groups, your CI/CD variables and your own runners, on your server
* [Work with git](./git.md)
* [Work with scion](./scion.md): the other type of repository, and its protocol
* [GitOps bump rules](./bump-rules.md): the version of a project, written in the repository of its deployment
* [Mirror rules](./mirror-rules.md): the protected branches of a project, pushed to GitHub or elsewhere
* [Secrets in Vault](./vault.md): the CI/CD secrets, read in HashiCorp Vault or OpenBao

## Know its limits

* [Differences with GitLab](./differences-with-gitlab.md)
* [Benchmark](./benchmark.mdx)
