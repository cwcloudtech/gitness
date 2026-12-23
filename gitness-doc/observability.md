---
tags:
  - gitness
  - observability
---

# Metrics, logs, traces and Discord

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

The runner has its own metrics, on the port 9252.

## OpenTelemetry

```shell
GITNESS_OTEL_ENDPOINT=http://collector:4317
# otlp/grpc (default) or otlp/http
GITNESS_OTEL_PROTO=otlp/grpc
```

The traces, the metrics and the logs are sent to this collector. Without an endpoint, nothing is sent.

## Logs

One JSON object by line, on the standard output. Each request has an identifier, `cid`, which is also in the `X-Cid` header of the answer. It is in the body of the errors too (`cid`), and the interface shows it with each error: *CID: 961bfdf44af4fb3c*. When something breaks on the server, the user only sees this identifier: look for it in the logs to find the cause.

## Discord

`DISCORD_TOKEN` is the end of a Discord webhook address (`<id>/<token>`). Gitness tells there what happens on the whole instance: sign-ins, new accounts, projects, groups and releases, errors, tokens consumed by the AI.

For the pushes, issues, merge requests, comments and pipelines of one project, use *Settings > Integrations > Discord* in this project. It is the same integration as in GitLab: the existing ones keep working.
