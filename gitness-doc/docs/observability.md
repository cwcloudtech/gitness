---
title: "Observability: metrics, logs, traces and chats"
sidebar_label: "Metrics, logs, traces and chats"
description: "Watch a Gitness instance: health checks, Prometheus metrics, OpenTelemetry traces, structured logs, and notices on Discord, Slack and other chats."
tags:
  - gitness
  - observability
---

# Metrics, logs, traces and chats

## Health

| Address | |
|---|---|
| `/v1/health` | `{"status": "ok"}` |
| `/v1/manifest` | Version and commit of the deployed image |
| `/-/liveness` | The process answers |
| `/-/readiness` | The database answers too, else 503 |

## Metrics

`gitness-api` gives Prometheus metrics at `/metrics`, on its own port (8080). The interface doesn't publish them: Prometheus has to reach the API directly.

| Metric | |
|---|---|
| `gitness_http_requests_total` | Requests, by route, method and status |
| `gitness_http_request_duration_seconds` | Time to answer |
| `gitness_ai_tokens_total` | Tokens consumed by the AI assistant |

An administrator also sees them in *Admin area > Overview*, one line per series, with a search and a filter by label (`method=GET`, `status=500`…). Two values of the same label show both; two different labels, only the series which have both. A histogram shows its number of measures and their average.

This table is the one of the instance of the API which answers, since it started. With [several instances](./scaling.md), only Prometheus has them all, and the past.

The same list is at `GET /v1/admin/metrics`, and in the command line: `gitness admin metrics ls --search http --label status=500`.

The runner has its own metrics, on the port 9252.

## OpenTelemetry

```shell
GITNESS_OTEL_ENDPOINT=http://collector:4317
# otlp/grpc (default) or otlp/http
GITNESS_OTEL_PROTO=otlp/grpc
```

The traces, the metrics and the logs are sent to this collector. Without an endpoint, nothing is sent.

## Logs

One JSON object by line, on the standard output. Each request has an identifier, `cid`, which is also in the `X-Cid` header of the answer. It is in the body of the errors too (`cid`), and the interface shows it with each error: *CID: 961bfdf44af4fb3c*. When something breaks on the server, the user only sees this identifier: look for it in the logs to find the cause. The [chats of the instance](#discord-slack-and-other-chats) get the cause with it, without the passwords which an address may hold. Choose a channel which only the administrators read.

## Discord, Slack and other chats

An administrator sets the chats of the instance in *Admin area > Integrations*, and a maintainer the ones of a project in *Settings > Integrations*. Create an incoming webhook in the chat, then paste its address. *Test* sends a message at once.

| Chat | Name in the API |
|---|---|
| Discord | `discord` |
| Slack | `slack` |
| Mattermost | `mattermost` |
| Microsoft Teams | `microsoft-teams` |
| Google Chat | `hangouts-chat` |
| Webex | `webex-teams` |
| Pumble | `pumble` |

The chats of the instance get two kinds of messages:

- the notices of the instance: each start of the API with its version, sign-ins, new accounts, projects, groups and releases, errors, bans, start and result of the [backups](./backup.md), e-mails which failed, tokens consumed by the AI,
- the checked events (pushes, issues, merge requests, comments, pipelines, start and result of the [bumps](./bump-rules.md) and of the [mirrors](./mirror-rules.md)) of **all the projects** without their own settings, the private ones too. Uncheck them all to only get the notices.

As in GitLab, a project uses its own settings, or else the ones of the closest group, or else the ones of the instance. A project can also turn a chat off, or go back to the inherited settings. The integrations which come from GitLab keep working. The settings of a group are read, but Gitness has no page to change them.

The address of a webhook is a secret: it is encrypted in the database, and neither the interface nor the API gives it back. An address on the local network is refused, unless `GITNESS_ALLOW_LOCAL_WEBHOOKS` is `true`.

```shell
curl --request PUT --header "PRIVATE-TOKEN: <token>" \
  --data-urlencode "webhook=https://hooks.slack.com/services/..." \
  "https://gitness.example.com/v1/admin/integrations/slack"
```

:::note
If Discord isn't set in the administration, the notices of the instance use the variable [`DISCORD_TOKEN`](./configuration.md), when it's there. Of the events of the projects, only the bumps and the mirrors use it. What the administration says wins, even when it turns Discord off.
:::
