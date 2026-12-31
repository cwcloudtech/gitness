---
title: "Gitness vs GitLab CE: the differences"
sidebar_label: "Differences with GitLab"
description: "What Gitness doesn't do yet, what it does in another way and what it adds to GitLab Community Edition: AI agents, scion projects, CI/CD and PostgreSQL."
tags:
  - gitness
  - GitLab
---

# Differences with GitLab

Gitness knows the database of GitLab Community Edition **19.x**. What it doesn't do yet stays in the database and on the disk: nothing is deleted.

## Not available

| | |
|---|---|
| Conan, Debian, RubyGems and Go packages, cleanup policies, dependency proxy | The [other packages and the images](#registries) are there |
| Unique domains and certificates of Pages | The [websites themselves](./pages.md) work: the certificates are in your proxy |
| Object storage for the cache of the runner | It stays on the runner |
| LDAP, WebAuthn keys | [Google, GitHub, Keycloak, any OpenID Connect server, or SAML](./sign-in.md) |
| Device flow, `client_credentials` and automatic registration of the OAuth applications | [The applications themselves](./identity-provider.md) work |
| GraphQL API | |
| Terraform states, Kubernetes agents, feature flags, error tracking | |
| Service desk, incoming e-mails | |
| Import of projects from GitHub, Bitbucket and others | [GitLab and Gitness](./synchronize.md) are copied |
| File locks of Git LFS | LFS itself works |
| Features of the paid editions (approval rules, security scanners' dashboards…) | |
| Duo and the other AI features | Gitness has [its own](#more-than-gitlab-ce-for-the-ai-agents) |

## Different

- **E-mails** are set in the administration, not in a file: CWCloud, Brevo, SendGrid or SMTP. The settings of `gitlab.rb` have to be typed again. See [E-mails](./emails.md). Nobody can answer by e-mail, and there is no summary of a push nor S/MIME signature.
- **Languages**: the interface is in English, French, Spanish, Italian, German, Arabic, Mandarin and Russian. It follows the browser until the user picks one.
- **Themes**: the modes, the six themes and the seven colorings of the code are those of GitLab, and the users keep the ones they had. The theme also gives its color to the buttons, orange by default. The users can't change the colors of the diffs nor the width of the pages. An administrator also chooses the [default theme, the logos and a CSS](./appearance.md) for the whole instance. Of GitLab's *Appearance* page, the title, the logos and the icon are taken over; the texts of the sign-in page, the header and footer messages and the PWA settings aren't.
- **Editing a file**: *Edit* opens Monaco, with the coloring of the extension of the file. The change is committed directly, or opens a merge request from a temporary branch, deleted once merged. The [Web IDE](./web-ide.md) is made with Monaco too, not with VS Code: it has no extensions, but it has [a terminal](#web-ide-terminal).
- **Access tokens** can live without an expiry date.
- **Background jobs** are in PostgreSQL. There is no Redis, no Sidekiq and no Gitaly.
- **Object storage**: one [S3 storage](./configuration.md#object-storage) for the uploads, the LFS objects, the artifacts, the logs and the backups. The files always go through the API, never by an address of the bucket. The git repositories stay on the disk, as in GitLab. The scion ones can go [to a bucket](./scion.md#storage-in-a-bucket).
- **Configuration** is in environment variables. The settings of `/etc/gitlab/gitlab.rb` aren't read, the ones of the administration are.

## The container and package registries {#registries}

The [registries](./registry.md) have the addresses, the API and the pages of GitLab: `docker`, `helm`, `npm`, `mvn`, `twine` and the others are set up in the same way. What changes is where the files are.

| | GitLab | Gitness |
|---|---|---|
| Where the images are | A registry to install beside GitLab, on its disk or in a bucket | A registry which the [infrastructure provider](./infrastructure.md) creates at your cloud, or a bucket: Gitness is [then the registry](./registry.md#in-a-bucket) |
| Where the packages are | On the disk of GitLab, or in one bucket for the whole instance | In a bucket which the provider creates, or which you give |
| Turned on by | The administrator, in `gitlab.rb` | An owner, for a project or for a group and all its projects |
| What is asked | Nothing | The **provider**, then the **region**. The name is the one of the project, with a random suffix |
| The keys | In `gitlab.rb` | In the database, encrypted, with a button to have them renewed |
| Without an infrastructure provider | | An owner [gives a bucket](./registry.md#give-a-bucket) |
| Several projects, several regions | One place for all | Each group or project can have its own |
| Helm charts | A classic index, or OCI | OCI only: `helm push` to `oci://` |
| The websites of [Pages](./pages.md) | On the disk, or in one bucket for the whole instance, with a server of their own to run | In a bucket, as the packages. The API serves them: nothing else to run |
| Images, packages and websites from before the migration | | To push again: the packages are listed, without their files. For the websites, run their job again |

## More than GitLab CE for the AI agents

GitLab's assistant, its agents and the skills which they read need a paid edition (Premium or Ultimate). The Community Edition has an MCP server, since 19.2. Gitness has all of this under the MIT license:

- an [assistant](./ai.md#the-assistant) in the interface, with the provider of your choice and your own subscription, which asks before it changes anything;
- a [token](./ai.md#its-token) made for each question, with your rights at most, revoked with the answer;
- an [MCP server](./ai.md#mcp-server) for your own AI client, which takes a personal access token;
- [skills](./skills.md) in the repositories, which all the coding agents find, and which the groups give to their new projects;
- an [agent and an MCP server on the command line](./cli.md#ai).

## More than GitLab: the scion projects

GitLab only has git repositories. Gitness has them too, and adds a second type of project, **scion**, made for many people or agents who work on the same branch. It's the architecture which [Anthropic described](https://www.anthropic.com/research/redesigning-source-control) for its own agents, with the open protocol of [CarterT27/scion](https://github.com/CarterT27/scion).

| | GitLab | Gitness, scion project |
|---|---|---|
| `main` moved since your last fetch | The push is refused: fetch, rebase, push again | The server rebases the change and lands it |
| 20 agents landing 60 changes on `main` at once, in the sources of Linux | [77 to 83 s with git, about 380 refused pushes](./scion.md#benchmark) | 3 to 3.4 s, no refusal |
| A corrected change | New commits or a forced push | A new revision of the same change |
| Merge requests, diffs, comments, pipelines | Yes | The same ones |
| `git clone`, `git fetch` | Yes | Yes, and `git push` too |
| Several servers | A shared disk, or Gitaly with its own disks | [Stateless instances](./scion.md#scale-out-without-any-state), with PostgreSQL and a bucket |
| Going from one type to the other | | In the settings, [both ways](./scion.md#convert-an-existing-project) |

The figures with git were measured on a git project of Gitness, not on a GitLab server. The refusals come from git itself, so they are the same on any server. [The tutorial](./scion.md) explains how to work with it.

## More than GitLab: the external reporters {#external-reporters}

GitLab opens the sign-up with all the rights, or as external users. Gitness adds the **external reporter**: anyone can register, confirm their address, then open issues on the public projects, and nothing else. An administrator can give them more rights later. [How to turn it on](./sign-in.md#sign-up).

## The labels are for the developers

In GitLab, a planner or a reporter can put a label. In Gitness, it takes a developer, because a label can [start an agent](./ai.md#ai-auto-dev).

In the list of the labels of an issue, a merge request or an epic, a developer can also type a name which doesn't exist and choose **Create the label**. It gets a random color, which can be changed in *Manage > Labels*.

## More than GitLab: export and import the labels {#labels-files}

In *Manage > Labels* of a project or a group, *Export* gives a JSON file with all the labels, the ones of the groups above too. *Import* adds them to another project or group:

- a label with the same name takes the color, the description and the priority of the file, and the issues keep it,
- a label which the project already gets from its group stays as it is,
- a wrong one is refused with the reason, and the others are imported.

It takes a developer to import. With the [command line](./cli.md):

```shell
gitness label export --project team/shop > labels.json
gitness label import labels.json --project team/other
```

## More than GitLab: export and import the boards {#boards-files}

*Plan > Issue boards* has the same two buttons. The file has the name of each board and of its lists, not the issues:

- a board with the same name takes the lists of the file, in their order, and the other boards stay as they are,
- a label which exists neither in the project nor in its groups is created, with a random color. To keep the colors, import the labels first,
- a wrong board is refused with the reason, and the others are imported.

It takes a developer to import. With the [command line](./cli.md):

```shell
gitness board export --project team/shop > boards.json
gitness board import boards.json --project team/other
```

## More than GitLab: the GitOps bump rules

When a pipeline is all green, Gitness writes the version of the project in the repository of its deployment. GitLab has no setting for it: each project needs a job, a script and an image with git.

| | GitLab | Gitness |
|---|---|---|
| Image tags in a YAML file | A job and a script to write | A [bump rule](./bump-rules.md) in the settings, with the tags as badges |
| Folders to copy, such as SQL migrations | In the script | In the rule: a Flyway migration which is already there is never rewritten |
| A push at the same moment, two pipelines in the wrong order | In the script | Tried again on the new commit, and the version never goes back |
| Reuse in another project | Copy the job and its script | Export and import in JSON |
| Repositories to bump | Git | Git, on any server, or [scion](./scion.md), on [one or several branches](./bump-rules.md#choose-the-branches-to-bump) |

[The tutorial](./bump-rules.md) explains it step by step.

## Mirrors

The push mirrors of GitLab aren't read. The [mirror rules](./mirror-rules.md) of Gitness take their place: they wait for a green pipeline when the project has a CI/CD, their credentials are in a CI/CD variable, and the branch can have another name there. They also work with [scion](./scion.md). They only push the protected branches you choose, not the tags.

## More than GitLab: a terminal in the Web IDE {#web-ide-terminal}

The Web IDE of GitLab only has a terminal once it's connected to a workspace or to a machine which you set up, so a compute to pay for. The one of Gitness has [a terminal](./web-ide.md#terminal) which runs in the browser, with nothing to install: `git`, `gitness`, `ls`, `cat`, `find`, `grep`, `sed`, `awk`, and their tubes. [Python](./web-ide.md#python) is built in too, with its standard library: a script reads and changes the files of the project. The terminal works on the files which are open, and signs in on its own with a token of 2 hours. It doesn't build your project.

Outside the Web IDE, [Web cli](./cli.md#web-cli) in the side bar opens the same terminal on any page, already signed in. From the page of a project, it has its files and commits on it. [Why it has no machine behind it](./web-ide.md#no-cloud-machine).

## More than GitLab CE: the epics

GitLab keeps the epics and their roadmap for its paid editions. Gitness has [both](./epics.md), on the tables of GitLab and with the same API: the epics of a GitLab Premium or Ultimate are there after a migration. In Gitness, an epic is closed with everything inside from its page. The epic boards, the linked epics, the health status and the comments of the epics aren't there.

## More than GitLab CE: the secrets in Vault

A CI/CD variable can be [a path in HashiCorp Vault or OpenBao](./vault.md), set once by an administrator. GitLab keeps its integration with Vault, the keyword `secrets`, for its paid versions: Gitness doesn't read this keyword. The administrators can also [browse the secrets, change them](./vault.md#browse-and-change-the-secrets) and [share one once](./vault.md#share-a-one-time-secret).

## CI/CD

- `run` (steps) and `secrets` (vaults) make the configuration invalid, as an unknown keyword would.
- A `pages` job runs, but nothing publishes its site.
- `include: component` finds the components of the same instance. There is no catalog.
- Canceling a pipeline stops it at once, even if a runner is slow or lost: its jobs don't wait for their `after_script`. Canceling a single job still runs its `after_script`; canceling it again forces it.
- There is no web terminal in the jobs, and no merge trains.

## PostgreSQL

| Version | |
|---|---|
| 17 | The one of the Compose file |
| 13 to 16 | Works |
| 12 and before | Can't work: GitLab's schema needs the version 13 |
