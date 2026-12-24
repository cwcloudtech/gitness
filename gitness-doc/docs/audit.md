---
description: "Find who changed what, when and from which IP address on your Gitness instance, with the audit trail and the IP addresses pages of the admin area."
tags:
  - gitness
  - security
---

# Audit trail and IP addresses

Two pages of the administration, *Audit trail* and *IP addresses*, tell who changed what and from where. They are for the administrators only.

## Audit trail

Each action which changes something is recorded: on the interface, with the API, the CLI, the assistant, and each `git push`, over HTTP or SSH. The sign-ins too, the refused ones included. The reads aren't.

| Recorded | |
|---|---|
| Who | The account, and how it signed in (session, token, job, SSH...). With `sudo`, the administrator and the account they acted for |
| What | The route, the project, the group or the account changed, the answer (status), and the names of the parameters sent |
| From where | The IP address and its location |
| `cid` | The identifier of the request, to find it [in the logs](observability.md#logs) |

The values of the parameters are never kept: neither the passwords nor the text of an issue. The requests of the runners aren't recorded, they would hide everything else.

An action stays in the trail when its account is deleted, with the name it had. Everything is deleted after a year, see `GITNESS_AUDIT_RETENTION_DAYS`.

## IP addresses

The page lists the addresses which reach the instance, with their country, their city, their provider and the accounts seen behind them. *Ban* refuses an address everywhere: interface, API, git over HTTP and SSH. An address never seen can be banned too.

An address can't be banned when:

* an administrator has used it, or
* it's your own.

A banned address is allowed again as soon as an administrator signs in from another one and lifts the ban, or as soon as an account seen behind it becomes an administrator. With several instances of the API, a ban is applied everywhere within 20 seconds.

A ban is told to the [chats of the instance](./observability.md#discord-slack-and-other-chats), and the attempts of a banned address too, once an hour.

If you're locked out, lift all the bans in the database:

```sql
UPDATE gitness_ips SET data = data - 'ban';
```

### The real address of the visitors

Behind a reverse proxy, gitness reads the address of the visitor in the `X-Real-Ip` header. The API only believes it when it comes from the local machine, a private network or an address of `GITNESS_TRUSTED_PROXY`: anyone could write it otherwise, and avoid a ban. If all your visitors have the address of your proxy, add it there.

### Location

The location comes from [ip-api.com](https://ip-api.com), then from [ipinfo.io](https://ipinfo.io) when the first one doesn't answer. **The public addresses of your visitors are sent to them**, once for each address, and in clear to the first one, whose free service has no HTTPS. The private addresses never are. `GITNESS_GEO_ENRICH_ENABLED=false` turns it off.

## Variables

They are the ones of the API.

| Variable | Default | |
|---|---|---|
| `GITNESS_AUDIT_ENABLED` | `true` | Records the actions |
| `GITNESS_AUDIT_RETENTION_DAYS` | `365` | Deletes the older actions, and the addresses not seen since then, except the banned ones. `0` keeps everything |
| `GITNESS_IP_GUARD_ENABLED` | `true` | Records the addresses and refuses the banned ones |
| `GITNESS_GEO_ENRICH_ENABLED` | `true` | Asks where the addresses are |
| `GITNESS_IPINFO_TOKEN` | none | Token of ipinfo.io, for more requests |
| `GITNESS_TRUSTED_PROXY` | none | Addresses or networks of your reverse proxies, separated by commas |

## API and CLI

```shell
gitness admin audit ls --user-id 12 --from 2026-12-01
gitness admin ip ls --search France
gitness admin ip ban 198.51.100.7 --reason "Password guessing"
gitness admin ip unban 198.51.100.7
```

The routes are under `/v1/admin/audit` and `/v1/admin/ips`, see [API](api.md).
