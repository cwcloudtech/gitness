# ai-instruct-1

Recreate `~/gitlab` (CE) in go+chi and react following the architecture of `~/cwclock`.

* gitness-api (go)
* gitness-ui (react)
* gitness-runner (go)
* gitness-cli (go)

## UX/UI

* Similar UI/UX (gitlab it's in vue.js but I want it in react and in SPA)
* Logo in [`assets/gitness-logo.svg`](./assets/gitness-logo.svg)

## Rules

* I want to keep the same PostgreSQL database but with a new Flywaydb migration system. The first migration must be transparent on an existing database (`if not exists` etc).
* The same filesystem : git directories, jobs logs and artifacts, etc
* Same environment variables in jobs
* Configuration : everything in environments variables, no config file
* Same API endpoints, including webhook for issue, merge requests, releases, etc
* Same CICD system and auto-devops system : an existing gitlab runner should continue to work with replacement
* Same issue and kanban board system with labels and so on

No AI features coming from gitlab.

=> Switching from gitlab to gitness should be completely transparent

On the same model of `~/cwclock` I want a local docker-compose to build and run the full stack and a `VERSION` file set to `0.0.1` and same CICD

Single binary also for async jobs like deleting old repos etc using goroutines.

I want it lighter.

## Some new features

* Personal access token should be kept longer : in gitlab it's stopped after one year but I prefer to have unlimited access
* OTEL/Prometheus metrics, logs and traces
* Discord notifyer
* OAS `/` route that document well the payloads
* `/v1/ai/mcp` route like cwcloud and embeded skills to use the API
* Same AI subscriptions and assistant feature (shareable with other users or entire groups)
* `/v1/ai/adapter` endpoint for cwcloud
* OIDC using Google, Github or Keycloack like cwcloud (do not re-use how it's implemented in gitlab)
* MFA/TOPT like cwclock (do not re-use how it's implemented in gitlab)
* Go cli like `~/cwc` with also embedded MCP server and agent

## Licence

MIT licence like cwclock (use the same LICENCE file).
