---
title: "AI assistant and MCP server for GitLab projects"
sidebar_label: "AI assistant and MCP server"
description: "An AI assistant which asks before it changes anything, an MCP server for your own AI client, skills for the coding agents and an agent on the command line."
tags:
  - gitness
  - AI
  - MCP
---

# AI assistant and MCP server

Gitness is made for the AI agents as much as for people: an assistant with its own temporary token, an MCP server, [skills](./skills.md) which any coding agent finds in the repositories, and an [agent on the command line](./cli.md#ai). All of it is open source and works with the provider of your choice.

GitLab's AI features (Duo) are not included. The assistant needs a subscription that you bring. The skills and the MCP server need none.

## Subscriptions

Each user adds theirs in *User settings > AI subscriptions*: OpenAI, Anthropic, Google, Mistral, DeepSeek, OpenRouter, CWCloud, or a LiteLLM gateway, with or without an OIDC token. The test button asks one question to the provider. When it fails, it shows the matching `curl` command, with the secrets hidden.

A subscription can be shared with a user or a whole group, its sub-groups included. They use it without seeing its key.

## The assistant

It answers from what you can see in Gitness, since it calls the API with your own rights. It asks you before it changes anything.

Ask it for example “the last 10 commits of Alice”, whatever the project, or “who is the biggest contributor of group/project?”. It follows the [skills](./skills.md) of the project, and can write new ones.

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
| `GITNESS_AI_ALLOW_PRIVATE_NETWORK` | `true` | Lets a subscription point to the local network, for a gateway, and the [sources of the skills](./skills.md#from-other-repositories) too |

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

It has two tools: `gitness_api` calls any route of the API, and `gitness_skill` reads the guides written for the AI models, and the [skills](./skills.md) of a project or of a group. An administrator has a third one, `gitness_appearance`, to change the [theme, the logos and the CSS](./appearance.md#with-an-ai) of the instance. A token with the `read_api` scope can only read.

Without any configuration, *AI prompt* in the interface gives the beginning of a prompt to paste in any chat, with a token which stops after 24 hours.

The [command line](./cli.md) has its own MCP server too, and an agent.

## From CWCloud

`POST /v1/ai/adapter` is the external adapter of CWCloud's CWAI. Declare the address `https://git.example.com/v1/ai/adapter` there, with a personal access token.
