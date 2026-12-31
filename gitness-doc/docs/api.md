---
title: "REST API v4 and webhooks, compatible with GitLab"
sidebar_label: "API and webhooks"
description: "Gitness answers to the REST API v4 of GitLab: same routes, same parameters, same tokens. How to call it, receive its webhooks, and what GraphQL covers."
tags:
  - gitness
  - API
---

# API and webhooks

## REST API

It's the REST API of GitLab, version 4: same routes, same parameters, same answers, same pagination headers. The clients made for GitLab work by changing their address.

```shell
curl -H "Private-Token: <token>" https://git.example.com/api/v4/projects
```

The documentation of all the routes, with their payloads, is at `/api-docs`, and the OpenAPI document at `/openapi.json`. This site has the [ones of gitness.cwcloud.tech](./rest-api.mdx). On the port of the API itself, the documentation is at `/`.

| Credential | Header |
|---|---|
| Personal, project or group access token | `Private-Token: <token>`, `Authorization: Bearer <token>` or `X-Api-Key: <token>` |
| Token of a CI job | `Job-Token: <CI_JOB_TOKEN>` |

What GitLab doesn't have is under `/v1`: sessions, MFA, AI, health. A JSON body doesn't need its `Content-Type` there. Under `/api/v4` it does, as in GitLab: without it, `curl -d` sends a form.

## Webhooks

Same events, same payloads and same headers (`X-Gitlab-Event`, `X-Gitlab-Token`) as GitLab: pushes, tags, issues, comments, merge requests, wiki, pipelines, jobs, deployments, releases.

A webhook which fails is tried again. Its last deliveries are shown in *Settings > Webhooks*, where you can send them again.

:::info
By default, a webhook can't reach the local network. `GITNESS_ALLOW_LOCAL_WEBHOOKS=true` allows it.
:::

## GraphQL

There is no GraphQL API.
