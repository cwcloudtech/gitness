---
title: "Import and synchronize another GitLab"
sidebar_label: "Copy other instances"
description: "Copy the groups, projects, issues and users of another GitLab or Gitness instance through its API, then bring its changes again and resolve the conflicts."
tags:
  - gitness
  - GitLab
---

# Copy other instances

An administrator can copy the groups, the projects and the issues of another GitLab, or of another Gitness, then bring its changes again whenever it's needed. The other instance only has to answer to its API: nothing is installed there, and nothing is changed there.

To replace a GitLab whose database and files you have, [migrate it](./migrate-from-gitlab.md) instead: the passwords, the tokens and the pipelines are kept too. To leave gitlab.com, with your variables and your runners, follow [this tutorial](./move-from-gitlab-com.md).

## Add an instance

In *Admin area > Synchronization > Add an instance*, give:

| Field | |
|---|---|
| Address | The one of the other instance, such as `https://gitlab.example.com` |
| Access token | A personal access token with the scopes `read_api` and `read_repository`. It's encrypted in the database, and never shown again |
| Group | Optional: only this group, with its subgroups. Without it, everything the token sees |
| Name | Optional: the address by default |

Then choose *Synchronize*. The copy goes on in the background, with a progress bar for each kind of thing, and you can leave the page. One which is stopped, or cut by a restart, goes on from where it was.

You can add as many instances as you want. An address on the local network is refused, unless `GITNESS_ALLOW_LOCAL_WEBHOOKS` is `true`.

Or with the [command line](./cli.md):

```shell
gitness admin remote create --url https://gitlab.example.com --token "$TOKEN" --group acme
gitness admin remote import 1
gitness admin remote get 1
gitness admin remote conflicts 1
```

## What is copied

- the groups, with their members, labels, milestones and boards;
- the projects, with their settings, members, topics, protected branches and tags, forks, repository, wiki and LFS files;
- the issues, the merge requests and their versions, with their labels, assignees, comments, threads and files;
- the releases.

They keep their paths, their numbers, their authors and their dates. Nobody gets an e-mail, a to-do or a webhook for what is copied, and no pipeline starts.

These ones aren't copied: CI/CD variables, pipelines, runners, webhooks, deploy keys, packages, snippets, avatars, reactions, time tracking, links between issues, epics, approvals, and groups invited in a project.

## The accounts

A person who already has an account here keeps it as it is. It's found by its e-mail address, then by its username. The others depend on the token:

| Token | New accounts |
|---|---|
| Of an administrator | All the accounts, with their address. Each person receives a link to choose a password, if the [e-mails](./emails.md) are set and if *Send the new accounts a link to choose their password* is checked |
| Of someone else | The API doesn't give the addresses: they come from the commits. Anyone can write any address in a commit, so these accounts wait for an administrator to approve them, in *Admin area > Users*. The person then receives the link |

Nobody becomes an administrator by a copy.

:::warning
Two people with the same username on both instances are taken for the same one, who gets the roles of both. Check the usernames before you copy an instance of which you don't know the users.
:::

## Bring the changes again

*Synchronize again* only reads what has changed since the last time. Both sides may have moved:

| | Result |
|---|---|
| A branch or a tag changed only there | It's updated here |
| A branch or a tag changed only here | It stays |
| A branch or a tag changed on both sides | It's a conflict, and nothing moves until you choose |
| An issue or a merge request changed on both sides | The last change wins, and the import tells which ones |
| New comments | They are added |
| Removed there | It stays here |
| A branch removed here | It stays removed |

An issue or a merge request which was created here with the number of another one there is never replaced: the import tells it.

## Resolve the conflicts

Each conflict shows the last commit of both sides, how many commits each one has of its own, and the most recent one. There are three ways out:

- **Open a merge request**: the other version arrives in a branch `sync/<instance>/<branch>`, with a merge request to yours. You resolve the conflicts there as for any other one. It's the only way which keeps the work of both sides.
- **Take the version of the other instance**: yours leaves the branch. Its last commit stays in the repository, so it can be found again by its SHA.
- **Keep the version from here**: you are asked again if the branch changes there.

A tag, or a branch of the wiki, only has the last two.
