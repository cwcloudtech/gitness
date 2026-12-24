---
tags:
  - gitness
  - AI
  - MCP
---

# AI assistant and MCP server

There is no AI in Gitness without a subscription that you bring. GitLab's AI features (Duo) are not included.

## Subscriptions

Each user adds theirs in *User settings > AI subscriptions*: OpenAI, Anthropic, Google, Mistral, DeepSeek, OpenRouter, CWCloud, or a LiteLLM gateway, with or without an OIDC token. The test button asks one question to the provider. When it fails, it shows the matching `curl` command, with the secrets hidden.

A subscription can be shared with a user or a whole group, its sub-groups included. They use it without seeing its key.

## The assistant

It answers from what you can see in Gitness, since it calls the API with your own rights. It asks you before it changes anything.

Ask it for example “the last 10 commits of Alice”, whatever the project, or “who is the biggest contributor of group/project?”.

It has its own page, *Your work > AI assistant*, and a round button at the bottom of every page as soon as you have a subscription, yours or a shared one. A conversation started there goes on in the page.

### Its token

The assistant never gets your session nor your own token. For each question, Gitness makes a token named `ai-agent-` and 6 characters, and revokes it as soon as the answer is there, even after an error or when you leave the page. The MCP server does the same for each call.

- It has your rights at most: from a token with the `read_api` scope, it can only read.
- It can reach neither the credentials (tokens, keys, CI variables, webhooks) nor git.
- During the answer, it's in *User settings > Access tokens*, with a badge. Revoke it there to stop the assistant at once.
- If Gitness stops before revoking it, it ends by itself after `GITNESS_AI_TOKEN_TTL_MINUTES`.

| Variable | Default | |
|---|---|---|
| `GITNESS_AI_TOKEN_TTL_MINUTES` | `120` | Life of the token which the assistant uses for a question |
| `GITNESS_AI_ALLOW_PRIVATE_NETWORK` | `true` | Lets a subscription point to the local network, for a gateway |

An answer can take more than a minute: a reverse proxy in front of Gitness has to wait long enough.

## MCP server

`/v1/ai/mcp` lets any AI client use Gitness, with a personal access token:

```json
{
  "mcpServers": {
    "gitness": {
      "type": "http",
      "url": "https://git.example.com/v1/ai/mcp",
      "headers": { "Authorization": "Bearer <personal access token>" }
    }
  }
}
```

It has two tools: `gitness_api` calls any route of the API, and `gitness_skill` reads the guides written for the AI models. A token with the `read_api` scope can only read.

Without any configuration, *AI prompt* in the interface gives the beginning of a prompt to paste in any chat, with a token which stops after 24 hours.

The [command line](./cli.md) has its own MCP server too, and an agent.

## From CWCloud

`POST /v1/ai/adapter` is the external adapter of CWCloud's CWAI. Declare the address `https://git.example.com/v1/ai/adapter` there, with a personal access token.
