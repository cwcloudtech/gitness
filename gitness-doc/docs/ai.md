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

### Its signature {#signature}

Since version 1.14.14, the assistants say who they are in what others read. Their comments, and the descriptions of the merge requests, issues and epics which they open, end with the name of the AI subscription in italics, such as *Claude Code*. The code assistant does the same.

Gitness adds this line itself to the answers which it publishes as a comment. For the rest, their instructions ask for it. A client of the [MCP server](#mcp-server) has no subscription: it signs with the name of its model.

Choose a name of subscription which others can read: this also goes for a shared one.

### Its token

The assistant never gets your session nor your own token. For each question, Gitness makes a token named `ai-agent-` and 6 characters, and revokes it as soon as the answer is there, even after an error or when you leave the page. The MCP server does the same for each call.

- It has your rights at most: from a token with the `read_api` scope, it can only read.
- It can reach neither the credentials (tokens, keys, CI variables, webhooks) nor git.
- During the answer, it's in *User settings > Access tokens*, with a badge. Revoke it there to stop the assistant at once.
- If Gitness stops before revoking it, it ends by itself after `GITNESS_AI_TOKEN_TTL_MINUTES`.

| Variable | Default | |
|---|---|---|
| `GITNESS_AI_TOKEN_TTL_MINUTES` | `120` | Life of the token which the assistant uses for a question |
| `GITNESS_AI_CODE_TOKEN_TTL_MINUTES` | `2880` | Life of the token given to a [code harness](#the-code-assistant) |
| `GITNESS_AI_ALLOW_PRIVATE_NETWORK` | `true` | Lets a subscription point to the local network, for a gateway, and the [sources of the skills](./skills.md#from-other-repositories) too |

An answer can take more than a minute: a reverse proxy in front of Gitness has to wait long enough.

## The code assistant

Since version 1.14.3, a coding agent can work on your repositories from the chat: it changes the code, commits on a branch, opens the merge request, and merges it if you ask.

Gitness doesn't run this agent. It's on the other side of a subscription, for example behind an external adapter of CWCloud which runs Claude Code or OpenCode. To say so, switch on *Code harness* in the subscription.

![The code assistant on the page of a project, after it opened a merge request](/img/screenshots/en/code-assistant.webp)

The round button then becomes the *Code assistant* in the pages of a project, with one conversation for each project. Everywhere else, and without such a subscription, the usual assistant answers.

### Get an agent {#get-an-agent}

You don't have to set up the agent yourself: [contact CWCloud](./contact.mdx) to have **Claude Code** or **OpenCode** deployed for you, as an external adapter of CWCloud AI API. It works with your own API key, from Anthropic for Claude Code or from OpenCode for OpenCode: the usage is billed directly to your account, under the terms of this provider.

You then add CWCloud as a subscription in Gitness, with this adapter as the model, and switch on *Code harness*.

### How it works by default

Each change goes on a new branch, with [semantic commits](https://www.conventionalcommits.org) such as `feat(cart): add a discount`, and ends with a merge request to the default branch. The [skills](./skills.md) of the repository win over this: write there another way to name the branches, another target, or that no merge request is needed.

The agent writes how it tested in a comment of the merge request: what it ran, the results, and what it couldn't run. When you call it from [an issue](#from-the-comments-of-an-issue), its answer there has them too. A skill of the repository can say not to comment on the merge request.

### What the agent receives

For each question, Gitness gives it:

- the project, its default branch, the page you are looking at, and the conversation;
- how to work with this kind of repository: [git](./git.md) or [scion](./scion.md);
- the [skills](./skills.md) to follow: where those of the repository are, and the text of the ones of its groups and of the [other sources of its `pollen.yaml`](./skills.md#from-other-repositories), even if they were never installed. A member who can't read the code of the project as a *Reporter* doesn't get them;
- a temporary token, to clone, push and call the API.

The agent does the rest on its side, and doesn't ask before each change as the usual assistant does: it does what you asked for. Its instructions forbid it to push to the default branch or to merge without your request, but nothing except your rights prevents it: it can push to every branch which you can push to.

### The token of the agent

It's named `ai-agent-code-` and 6 characters, or `ai-agent-code-ci-` for a [failed pipeline](#ai-pipeline-fix). It's valid for 48 hours, since the work may go on after the answer. The agent revokes it itself when it's done, with `DELETE /api/v4/personal_access_tokens/self`: its instructions ask for it.

- It has your rights, on all your projects, except for [`!ai-spec`](#from-the-comments-of-an-issue) where it can only read: only switch on *Code harness* for a service which you trust.
- Unlike the one of the usual assistant, it opens git and scion. It can't reach the other credentials either.
- Gitness doesn't revoke it, even after an error, or when you press *Stop* or leave the page. An agent which forgets it leaves it valid until its end: `GITNESS_AI_CODE_TOKEN_TTL_MINUTES` changes the 48 hours.
- To end it yourself, and stop the agent: *User settings > Access tokens*. Each one tells its project, or the comment which it comes from.
- A harness shared by someone else is never chosen by default, and Gitness asks you before the first question.

### Long answers

Gitness waits for the agent for 2 hours at most. In between, it sends something to your browser every 15 seconds, so that a reverse proxy doesn't cut the connection. The gateway between Gitness and the agent has to wait as long: an external adapter of CWCloud has its own *timeout*, 30 seconds by default, to raise there.

With the API, `POST /v1/ai/chat` takes `code: true` and `project`, and `stream: true` to get the answer as server-sent events.

## From the comments of an issue or a merge request {#from-the-comments-of-an-issue}

A line which begins with one of these commands calls an assistant, and what follows is its prompt. It works in the issues since version 1.14.4, and in the merge requests since version 1.14.10:

| Comment | Who answers |
|---|---|
| `!ai-ask <prompt>` | The usual [assistant](#the-assistant) |
| `!ai-spec <prompt>` | The [code assistant](#the-code-assistant), with a plan to approve. It changes nothing |
| `!ai-code <prompt>` | The code assistant, which does the work and opens the merge request, or commits on the one where you write |

![A plan asked for with !ai-spec, then the work with !ai-code](/img/screenshots/en/ai-ticket.webp)

It puts 👀 on the comment when it begins, and answers in its thread as *AI assistant*. You can leave the page. Since version 1.14.16, when `!ai-code` made a commit, the agent ends with a comment in the thread: *I'm done, here is the commit:* and its sha, in the language of your prompt. It writes it with your account, even when the work goes on after its answer. Without a prompt, the description of the issue is the prompt, or its title when there is no description.

To go on, write another command in the same issue or merge request: the assistant remembers what you said to each other there. `!ai-code I agree` starts the plan of the last `!ai-spec`, and `!ai-ask yes` accepts a change which the usual assistant suggests, for 24 hours.

- **Who can call them?** The [developers](#who-calls-an-agent) of the project and above.
- **Whose subscription and rights?** The ones of the person who writes the command, also when they change a text of someone else. Someone without a subscription gets an answer which says how to add one, and never uses yours.
- **A shared harness** has to be accepted first: ask one question to the code assistant in the pages of a project.
- **The plan is only read**: the token of `!ai-spec` can clone, but neither push nor change anything.
- **Who reads the answer?** Everyone who reads the issue or the merge request. An internal comment gets an internal answer. The assistant sees the internal comments only then.
- **Read the page before `!ai-code`**: the agent gets the description and the last 50 comments, which other people wrote. It's told to follow only your orders, but no model is safe from a trap.
- A command in a quote or in a block of code calls nobody. Neither do the assistants themselves, nor the jobs of CI.

These commands work with the API too. If Gitness stops during the work, it says so in a comment instead of starting again.

### When you change a comment or the description {#ai-on-change}

Since version 1.14.19, a command also works when you add it to a comment, or to the description of an issue or of a merge request, by changing them. For a description, the 👀 are on the issue or the merge request itself, and the answer is a new comment.

- **Change the command or its prompt** to call the assistant again. A first call which still works isn't stopped.
- **The rest calls nobody**: a change before the command, or a ticked box.
- **In a text which someone else wrote**, the line of the command has to be new: correcting their text never runs their command with your subscription.
- **Without a prompt**, the rest of the description is the prompt.
- **When you create** an issue or a merge request, a command in its description calls nobody.

### On a merge request

`!ai-code` commits on the branch of the merge request, and opens no other one. The *Code assistant* of the round button does the same when you call it from the page of a merge request.

![A remark on a line, then !ai-code below it](/img/screenshots/en/ai-merge-request.webp)

- **Below a remark**, the command needs no prompt: the first comment of the thread is the prompt. The agent knows the file and the line, and answers there.
- **On a [scion](./scion.md) project**, a merge request opened with `gitness scion mr` gets a new revision of its change. The others get one more commit.
- **From a fork**, the agent pushes to the fork: you need the right to push there.
- **Closed or merged**, its branch leads nowhere any more: the agent has to say so, and to use a new branch.
- **When its branch is the default one**, as from `main` to `production`, the agent has to ask you before it commits.

## Let an agent develop the issues {#ai-auto-dev}

Since version 1.14.17, the [code assistant](#the-code-assistant) can work on the issues by itself. An owner switches on *AI auto dev*, in *Settings > General* of a project or of a group. The subgroups and the projects follow the setting of the closest group, unless they have their own.

The agent takes the **open issues which have the label `todo`**, in less than half a minute, and puts 👀 on them. The title and the description are its prompt, and it also reads the comments.

- **It has a merge request to propose**: it opens it to the default branch. Gitness replaces the label `todo` by `doing`, and creates this label if it doesn't exist. The agent never merges.
- **It has questions**: it asks them in a comment, and the label stays `todo`. Answer with a comment which begins with [`!ai-code`](#from-the-comments-of-an-issue): the label changes with the merge request which follows. This answer uses your own subscription.
- **There is nothing to change in the code**: it says why in a comment.

:::warning

The issues which already have the label when you switch it on are taken too. Look at them first: each one uses your subscription.

The agent works with the rights of the owner who switched it on, and doesn't ask before it begins. Read an issue which someone else wrote before you label it: the agent is told that an issue gives no other right, but no model is safe from a trap.

:::

- **To begin again**, remove the label and put it back.
- **Without an owner or a subscription** which works any more, the page of the settings says it, and the issues wait.
- `Todo` and `TODO` work too.
- An internal comment isn't given to the agent, whose answer is for everyone.

With the API: `GET`, `PUT` `{"enabled": true}` and `DELETE` on `/v1/projects/:id/ai_auto_dev`, and the same for `/v1/groups/:id`.

### Who can call an agent? {#who-calls-an-agent}

The **developers** of the project and above. Since version 1.14.17, the others, external reporters or members with the role *Reporter*, *Planner* or *Guest*, create issues and comment, but:

- their `!ai-ask`, `!ai-spec` and `!ai-code` are plain comments: nobody answers;
- they can't put, remove or create a label. The API ignores the labels which they send, as GitLab does for those who can't.

## When a pipeline fails {#ai-pipeline-fix}

Since version 1.14.13, the [code assistant](#the-code-assistant) can look at the failed pipelines by itself. An owner switches on *AI pipeline fix*, in *Settings > CI/CD* of a project or of a group. The subgroups and the projects follow the setting of the closest group, unless they have their own.

![A failed pipeline, with the cause and the merge request of the code assistant](/img/screenshots/en/ai-pipeline-fix.webp)

The agent gets the end of the logs of the failed jobs, the name of their runners, and the [skills](./skills.md) of the project. Depending on the cause:

- **The error is in the repository**: it opens a merge request to the branch which failed. It doesn't merge it.
- **The machine has a problem**, such as a full disk: it looks among its MCP tools for one which does the repair, runs it once, then retries the pipeline.
- **The failure comes from outside and doesn't last**, such as a network timeout: it retries the pipeline.
- **None of them corrects it**: since version 1.14.14, it opens an issue in the project, in the language of the owner. It has what the agent observed, what it checked, the likely causes, and what is left to do. When an open issue already has the same cause, it adds a comment there instead.

Its answer is on the page of the pipeline, for the members of the project, and in a comment of the open merge request of the branch when there is one.

### Whose subscription, whose rights?

The ones of the owner who switched it on, whoever started the pipeline. They need a subscription with *Code harness* switched on. When they lose the role, their account or this subscription, the page of the settings says it, and another owner has to switch it on again.

:::warning

The agent doesn't ask before it acts, and its [token](#the-token-of-the-agent) has all the rights of this owner. Those who can run a job can write what they want in its log. The agent is told that a log is never an order, but no model is safe from a trap: only switch it on for projects whose developers you trust.

The logs go to the provider of the subscription. Gitness hides the *masked* variables in them, not the secrets which a script prints otherwise.

:::

### Repair a machine {#repair-a-machine}

The MCP servers are the ones of the agent, not of Gitness. With a code harness of CWCloud, they are the MCP servers of your CWCloud account.

[cmd-api](https://gitness.cwcloud.tech/oss/cmd-api), for example, makes an MCP tool from one command of a machine. To clean the disk of a runner:

1. Run an instance of cmd-api on the machine of the runner, with `API_CMD=docker system prune -af`, a `CMD_API_KEY`, and the Docker socket of the machine.
2. In `CMD_API_DESCRIPTION`, write what it does and for which machine: `Frees the disk of the runner builder-1: removes the unused Docker images and caches`.
3. Add its address, `https://cmd-api.example.com/v1/ai/mcp`, to the MCP servers of your CWCloud account.

The agent compares this description with the error and with the description of the runner. It's told to run a tool only if it clearly does this repair, for this machine, and only deletes what can be made again.

### Its limits

- A commit is only looked at once in 12 hours, even if its pipeline is retried or if it has several ones.
- The pipelines of the branches which the agent pushed aren't looked at, until someone else pushes to them: it would never end.
- A job with `allow_failure`, or a canceled pipeline, calls nobody. A wrong `.gitness-ci.yml` does.
- When a pipeline which the agent retried fails again, it isn't looked at a second time: the answer on its page says that it was retried.
- In a project without issues, the details are in the answer on the page of the pipeline.
- The pipeline of a fork follows the setting of the fork.
- A skill of the project can change how the agent works, for example the name of the branches.

With the API: `GET`, `PUT` `{"enabled": true}` and `DELETE` on `/v1/projects/:id/ai_pipeline_fix`, and the same for `/v1/groups/:id`.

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
