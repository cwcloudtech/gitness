---
title: "GitOps tutorial: bump rules"
sidebar_label: "GitOps bump rules"
description: "Write the version of a project in the repository of its deployment when its pipeline is all green: image tags, folders, SQL migrations, over git or scion."
tags:
  - gitness
  - GitOps
  - CI/CD
---

# GitOps bump rules

With GitOps, a repository describes what is deployed: an Ansible playbook, a Helm chart, an ArgoCD application. When a new version of your application is built, somebody has to write it there. It's often a job, with a script and a JSON file in each project.

A **bump rule** does it without any job nor script. When a pipeline of a protected branch or of a protected tag is all green, Gitness takes the version of the project and commits it in the other repository.

In this page, the project `team/shop` has its version in a file `VERSION`, and `infra/playbook` deploys it. Its file `env/prod.yml` has the tags of the images:

```yaml
shop_api_tag: "1.4.0"  # the API
shop_ui_tag: "1.4.0"
```

## 1. Protect the branch

Only a **protected** branch can bump. The default branch is protected from the start. For another one: *Settings > Repository > Protected branches*.

The branch has to be protected when the pipeline begins, and still be when it ends.

If your versions are git tags, protect them instead, such as `v*`: *Settings > Repository > Protected tags*. [See below](#versions-from-the-tags).

## 2. Give the credentials

In `infra/playbook`, create an access token (*Settings > Access tokens*) with the role Maintainer and these scopes:

| The repository to bump | Scopes |
|---|---|
| Git | `write_repository`, and `read_api` to list its protected branches in the form |
| Scion, on Gitness | `api` |

Then, in `team/shop`, create a CI/CD variable (*Settings > CI/CD > Variables*), such as `GIT_INFRA_CREDENTIALS`. Mask and protect it. A variable of a group above, or of the instance, works too.

**Its value must be `USERNAME:PASSWORD`**, such as `bot:glpat-…`. The password is the token. Gitness checks this format when you save the rule and before each bump. A token alone is refused.

## 3. Create the rule

In `team/shop`: *Settings > Repository > GitOps bump rules > Add bump rule*.

| Field | Example | |
|---|---|---|
| Name | `production` | Unique in the project |
| Protected branch or tag | `main` | Its pipelines bump. The list has the branches, then the tags, each one with its badge |
| Protocol | `git` | `git` or `scion`, the one of the **other** repository |
| Repository to bump | `https://git.example.com/infra/playbook.git` | Over HTTPS. `$$CREDS@` is added when you didn't write it |
| Variable which replaces `$$CREDS` | `GIT_INFRA_CREDENTIALS` | |
| Branches to bump | | The default one when there is none. [One or several](#choose-the-branches-to-bump), from the protected branches |
| YAML file of the tags | `env/prod.yml` | It must exist |
| Tags to bump | `shop_api_tag`, `shop_ui_tag` | |
| Folders to override | | [See below](#copy-folders-and-sql-migrations) |
| Version file | `VERSION` | Its first line is the version. Only for a branch |
| Prefix | | `ee-` writes `ee-1.5.0` |

![The form of the bump rule production](/img/screenshots/en/bump-rule.webp)

A project can have several rules, for the same branch or for others: one for the staging, one for the production.

In the table and in the form, the tags and the branches to bump are badges: the cross removes one, once you confirm, and **+** adds others.

![The bump rules of a project, with their last bump](/img/screenshots/en/bump-rules.webp)

## 4. Release

Write `1.5.0` in `VERSION`, commit and push on `main`. When the pipeline is green, `infra/playbook` gets a commit *Bump shop to 1.5.0*, with the link of the pipeline:

```yaml
shop_api_tag: "1.5.0"  # the API
shop_ui_tag: "1.5.0"
```

The comments and the order of the file stay. ArgoCD, Flux or the pipeline of `infra/playbook` does the rest.

## Versions from the tags

Choose a protected tag in place of a branch, such as `v*`, when a project releases its versions with git tags. There is no version file then: **the name of the tag is the version**.

| Tag | Version |
|---|---|
| `1.5.0` | `1.5.0` |
| `v1.5.0` | `1.5.0`, without its `v` |
| `v1.5.0-rc.1` | `1.5.0-rc.1` |
| `latest`, `v1.5`, `release-1.5.0` | None: these tags don't bump |

The names follow [semver](https://semver.org). A tag bumps when it matches the one of the rule **and** is protected.

Push `v1.5.0`: once its pipeline is green, so once its images are published, `infra/playbook` gets `1.5.0`. If it already has a newer version, nothing changes: you can release `v1.4.1` after `v1.5.0`.

A version such as `1.5.0-rc.1` bumps too. To keep them out of the production, give them another name, such as `rc-1.5.0`, or protect and choose other tags.

## When does it bump?

When the pipeline of the branch or of the tag is **all green**. There is no bump when:

- a job failed or was canceled, **even with `allow_failure: true`**;
- a manual job which blocks the pipeline still waits;
- it's the pipeline of a merge request, or a child pipeline;
- it's the pipeline of a tag which isn't protected, or whose name isn't a version.

The bump is a background task: neither the pipeline nor the push waits for it. If it fails, it's tried again, three times in all. If someone pushes to the other repository at the same moment, the bump starts again from the new commit: it never forces a push.

When two pipelines end in the wrong order, the older one doesn't bring the version back.

The [chats](./observability.md#discord-slack-and-other-chats) get a message when a bump starts, and its result when it ends, unless *GitOps bump* is unchecked in their settings. The column *Last bump* tells how it went:

| State | |
|---|---|
| Running | The task works or waits for its next try |
| Bumped | The other repository has a new commit |
| Up to date | It already had this version and these files, or a newer version than the tag: no commit |
| Failed | The reason is below |

### Bump by hand

The button with a triangle, next to *Edit* and *Delete*, bumps now from the **last commit** of the branch, or from the tag which has the **latest version**: `v1.10.0` comes after `v1.9.0`. It's useful for a new rule, or once you have repaired what failed. It works for a disabled rule too.

If its last pipeline isn't all green, or if there is none, Gitness asks you to confirm first: some images of this version may be missing.

To go back to an older tag, name it on the command line: `gitness bump-rule run 4 --ref v1.4.0`.

## Choose the branches to bump {#choose-the-branches-to-bump}

Without any choice, a rule bumps the default branch of the other repository. With **+**, next to *The default one*, choose one or several branches, such as `staging` and `production`: they are bumped **in place of** the default one. To keep it, add it too.

- Each branch gets its own commit, from its own files. The YAML file has to be in each one.
- A branch which fails doesn't stop the others. *Last bump* then tells *Failed*, with the name of each branch and the reason.
- When you remove the last badge, the rule goes back to the default branch.

## The tags

A tag is a key of the YAML file. A dot goes into a key: with `image.tag`, this file changes.

```yaml
image:
  repository: registry.example.com/shop
  tag: "1.5.0"
```

A key without a dot which isn't there is added at the end of the file.

Every tag of the rule gets the version, even the one of an image which this pipeline didn't build. If your pipeline only builds the images which changed, make sure that the others exist with this version too.

## Copy folders and SQL migrations

A rule can also copy folders of the project to the other repository. For instance, `shop-db/migrations` to `roles/shop/files/migrations`, for a playbook which runs Flyway.

- The files of the project **replace** the ones of the other repository.
- **Nothing is deleted** there.
- With *Only add the missing files*, those which are already there never change.

The SQL migrations need more care: Flyway keeps a checksum of the ones it ran, and refuses to start when one of them changes. So Gitness follows its names, without any setting:

| File | |
|---|---|
| `V12__add_orders.sql`, `U12__add_orders.sql` | Added when missing. **Never rewritten** once it's there |
| `R__views.sql` | Replaced: Flyway runs it again when it changes |
| Any other file | Replaced |

If the other repository has another migration with the same version, such as `V12__other.sql`, Flyway would refuse both. The bump fails and names the two files, and nothing is committed.

With another tool than Flyway (Alembic, Liquibase, numbered files such as `001_init.sql`), tick **Only add the missing files**.

## A scion repository

Choose the protocol **scion** when the repository to bump is a [scion project](./scion.md). The bump sends a changeset and lands it on the branch, even when the branch moved meanwhile. For a project of Gitness, `git` works too.

- On Gitness, the address is the one of the project, such as `https://gitness.example.com/infra/playbook`, and the password is an access token.
- On another scion server, the address is the one of the server, such as `https://scion.example.com`. The variable has the name and the secret of a service. This server doesn't list its branches: type the name, `main` by default.

The protocol is only about the repository to bump. Your own project can be of any type.

## Export and import

*Export* gives a JSON file with the rules which are ticked, or all of them. *Import* adds them to a project, and a rule with the same name is replaced. The wrong ones are refused with the reason, and the others are imported.

```json
{
  "kind": "gitness_bump_rules",
  "bump_rules": [
    {
      "name": "production",
      "enabled": true,
      "branch": "main",
      "protected_tag": "",
      "version_file": "VERSION",
      "prefix": "",
      "protocol": "git",
      "git": "https://$$CREDS@git.example.com/infra/playbook.git",
      "variable": "GIT_INFRA_CREDENTIALS",
      "target_branches": [],
      "file": "env/prod.yml",
      "tags": ["shop_api_tag", "shop_ui_tag"],
      "folders": [
        {"source": "shop-db/migrations", "target": "roles/shop/files/migrations", "keep": false}
      ]
    }
  ]
}
```

For a tag, `branch` is empty and `protected_tag` has its name, such as `v*`.

`target_branches` is optional: without it, or when it's empty, the rule bumps the default branch of the other repository, such as `main`. An older export, with `target_branch`, still works.

The file has the name of the variable, never its value. The branch or the tag must be protected and the variable must exist in the project which imports it.

## On the command line

```shell
gitness bump-rule ls
gitness bump-rule create --name production --branch main \
  --git https://git.example.com/infra/playbook.git --variable GIT_INFRA_CREDENTIALS \
  --file env/prod.yml --tags shop_api_tag,shop_ui_tag
gitness bump-rule create --name cli --protected-tag 'v*' \
  --git https://git.example.com/infra/playbook.git --variable GIT_INFRA_CREDENTIALS \
  --file env/prod.yml --tags shop_cli_version
gitness bump-rule update 4 --target-branch staging,production
gitness bump-rule run 4          # now, from the last commit or the latest version of the tags; --force when the pipeline isn't green
gitness bump-rule export > rules.json
gitness bump-rule import rules.json --project team/other
```

The [API](./api.md) has the same routes, under `/v1/projects/:id/bump-rules`. The maintainers of the project can use them, but not the AI assistant.

## When it fails

| Message | What to do |
|---|---|
| The branch or the tag isn't protected | Protect it, then run a new pipeline |
| The tag isn't a version | Name it like `1.2.3` or `v1.2.3` |
| The variable doesn't exist for all the environments | Create it with the scope *All* (`*`) |
| The variable must be `USERNAME:PASSWORD` | Add the username before the token, with a colon |
| The repository refuses the credentials | Check the token: its expiry date and its scopes |
| The repository refuses the change | The token needs a role which can push to this branch, often Maintainer |
| This repository isn't a scion project | Choose the protocol `git` |
| This repository is on the local network | An administrator has to allow the requests to the local network |
