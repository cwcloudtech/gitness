---
title: "Skills for AI coding agents"
sidebar_label: "Skills of the AI agents"
description: "Write once how your team works in a SKILL.md file, and share it with every project of a group: the AI coding agents find it in the repositories."
tags:
  - gitness
  - AI
  - skills
---

# Skills of the AI agents

A skill is a Markdown file which teaches a task to the AI agents: review the code your way, prepare a release, write a migration. The agent sees its name and its description, and reads the rest when the task comes up. The format is the one of [Agent Skills](https://agentskills.io).

In Gitness, the skills of a project are **files of its repository**. They are reviewed in a merge request, they follow the branches, and they are there for any agent which opens a clone, with or without Gitness.

## In a project

*Code > AI skills* lists them. A developer writes one with a rich text editor, or in Markdown, and saves it on the branch of their choice.

Each change is one commit, which also keeps the links up to date:

| File | Content |
|---|---|
| `.agents/skills/<name>/SKILL.md` | The skill, once |
| `.claude/skills/<name>/SKILL.md` | A link to it |
| `AGENTS.md` | The list of the skills |
| `AGENT.md`, `CLAUDE.md`, `GEMINI.md`, `.github/copilot-instructions.md` | A link to `AGENTS.md` |

The missing files are created. In a file which you already have, Gitness only writes between its two `gitness:skills` comments. It leaves alone a file which already mentions `AGENTS.md`.

## In a group

*Code > AI skills* of a group is for its maintainers. These skills are in the database, and Gitness writes them in the repository of **each new project** of the group and of its subgroups, with all the files above. When two groups have a skill of the same name, the closest to the project wins.

- An empty project, without a README, gets nothing: you may be about to push an existing repository. Start it with a README, or use *Update the skills* afterwards.
- The projects which are already there get a change with *Update the skills*, or with `gitness skill sync`. Nothing is changed behind your back.

## From other repositories

The skills can also come from other repositories, or from a site which publishes some. They are listed in `pollen.yaml`, at the root of the repository, in the format (version 2) of [pollen](https://github.com/groupbees/pollen), an open source tool which installs skills from a command line. A `pollen.yml` works too.

```yaml
version: 2
repos:
  - repo: https://git.example.com/platform/skills.git
    revision: v1.2.0
    skills:
      - path: skills        # each directory with a SKILL.md
        exclude: ^draft-
  - repo: local             # the skills of this repository, somewhere else than in .agents/skills
    skills:
      - path: tools/skills
discovery:
  - url: https://skills.example.com
    skills:
      - name: incident-report
```

- `repos` takes a branch, a tag or a commit in `revision`. A repository of the same Gitness is read with your rights, even if it's private. Another one has to be public.
- `discovery` reads `/.well-known/agent-skills/index.json` ([the proposal](https://github.com/cloudflare/agent-skills-discovery-rfc)), and refuses a file whose digest isn't the announced one.
- `clients` chooses between `claude-code`, `opencode` and `all`.

Give a `pollen.yaml` to a group too: its new projects start with it, and with its skills already installed.

*Update the skills* takes the last version of each source. A skill which you wrote or changed in the project is kept, and one which left its source is removed. `.gitness/skills.lock` tells where each one comes from.

Two things differ from pollen: the `agents` entries are read but not installed, and each tool has its own record of what it installed. To run pollen in a repository where Gitness already installed the skills, use its `--force` option.

An update installs at most 100 skills, from 20 sources, of 10 MB and 200 files each. A skill tells an agent what to do: read those of others before you install them, as you would for a dependency.

## With the assistant

The [assistant](./ai.md) sees the skills of the project you are talking about and follows them. With a [code harness](./ai.md#the-code-assistant), a coding agent follows them on the repository, with those of the other sources. It can also write one for you: “make a skill from the way we did the last three releases”. The MCP server gives them to your own client, with the `gitness_skill` tool.

## From the command line and the API

```shell
gitness skill ls
gitness skill create --name release --description "Prepare a release" --content "$(cat release.md)"
gitness skill sync --branch skills/update          # then open a merge request
gitness skill group create -g platform --content "$(cat SKILL.md)"
gitness skill group configure -g platform --content "$(cat pollen.yaml)"
```

The routes are in the [API documentation](./api.md): `/v1/projects/:id/skills`, `/v1/projects/:id/skills-sync`, `/v1/groups/:id/skills` and `/v1/groups/:id/skills-config`. `POST /api/v4/projects` takes `skills` to ask for them, or to do without.
