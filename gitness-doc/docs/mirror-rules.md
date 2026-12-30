---
title: "Tutorial: mirror a repository"
sidebar_label: "Mirror rules"
description: "Push a protected branch of a project to GitHub, GitLab, Bitbucket or another Gitness when its pipeline is all green, or at each push without any CI/CD, over git or scion."
tags:
  - gitness
  - git
  - CI/CD
---

# Mirror rules

You work on Gitness, and you want the same code on GitHub, GitLab, Bitbucket or another Gitness. It's often a job, with a script which runs `git push -f` on each remote, and a runner which has the keys.

A **mirror rule** does it without any job nor script. When a pipeline of a protected branch is all green, Gitness pushes its commit to the other repository. A project without any CI/CD is mirrored at each push.

In this page, the branch `main` of the project `team/shop` is copied to `https://github.com/example/shop.git`.

## 1. Give the credentials

On the other server, create an access token which can push to the repository:

| The other repository | Token |
|---|---|
| GitHub | A fine-grained token with *Contents: read and write*, and *Workflows* when the repository has GitHub Actions |
| GitLab, Gitness | `write_repository`, with a role which can push to the branch. Add `read_api` to list its branches in the interface |
| Scion project of Gitness | `api` |

Then, in `team/shop`, create a CI/CD variable (*Settings > CI/CD > Variables*), such as `MIRROR_CREDENTIALS`. Mask and protect it. A variable of a group above, or of the instance, works too: one is enough for all the projects.

**Its value must be `USERNAME:PASSWORD`**. The password is the token. A token alone is refused.

## 2. Create the rule

In `team/shop`: *Settings > Repository > Mirror rules > Add mirror rule*.

| Field | Example | |
|---|---|---|
| Protected branch | `main` | The branch to mirror. Only the [protected ones](./bump-rules.md#1-protect-the-branch) are in the list. The default branch by default |
| Protocol | `git` | `git` or `scion`, the one of the **other** repository |
| Target repository | `https://github.com/example/shop.git` | Over HTTPS. `$$CREDS@` is added when you didn't write it |
| Variable which replaces `$$CREDS` | `MIRROR_CREDENTIALS` | |
| Target branches | | Optional. Without any, the branch which has the same name |
| Enabled | | |

![The form of a mirror rule to GitHub](/img/screenshots/en/mirror-rule.webp)

A project can have several rules, such as one for each repository. In the table and in the form, the target branches are badges: the cross removes one, once you confirm, and **+** adds others. A branch which isn't there yet is created.

:::warning
The push is **forced**: the target branch becomes the same as yours, and the commits which were only there are lost. Don't work on it.
:::

## When does it mirror?

When the pipeline of the branch is **all green**, as for the [bump rules](./bump-rules.md#when-does-it-bump). There is no mirror when a job failed or was canceled, even with `allow_failure: true`, nor for the pipelines of the merge requests and of the tags.

A project **without any CI/CD** has nothing to wait for: each push to the branch is mirrored at once. It's a project which has no configuration file, and in which Auto DevOps finds nothing to do, or whose pipelines are disabled in its settings.

A project which has a CI/CD always waits for a green pipeline. A push which starts none, because of `[ci skip]` or of the rules of its jobs, goes with the next green one.

- The commit of the pipeline, or of the push, is pushed, with its history. The tags, the other branches and the files of Git LFS aren't.
- It's a background task: neither the pipeline nor the push waits for it. If it fails, it's tried again, three times in all, unless another try would say the same.
- When two pipelines end in the wrong order, the older one doesn't take the branch back. Neither does an older push.
- With several branches, one which fails doesn't stop the others.

The column *Last mirror* tells how it went: *Running*, *Pushed*, *Up to date* when the branches already had this commit, or *Failed* with the reason.

![The mirror rules of a project, with their last mirror](/img/screenshots/en/mirror-rules.webp)

### Mirror by hand

The button with a triangle mirrors now the **last commit** of the branch. It's useful for a new rule, or once you have repaired what failed. It works for a disabled rule too.

If its last pipeline isn't all green, or if there is none, Gitness asks you to confirm first.

## Get a notice

The [chats](./observability.md#discord-slack-and-other-chats) (Discord, Slack, Teams…) get a message when a mirror starts, and another one when it ends, with its result: `success`, `unchanged`, or `failed` and the reason. They are the ones of the project, or else the ones of the instance.

To stop them, uncheck *Mirror* in the settings of the chat: *Admin area > Integrations* for the instance, *Settings > Integrations* for a project. The bumps have their own checkbox, *GitOps bump*.

## A scion repository

Your project can be of any type, git or [scion](./scion.md): both are mirrored in the same way.

Choose the protocol **scion** when the other repository is a scion project of a Gitness. Its address is the one of the project, such as `https://gitness.example.com/team/shop`. Each commit becomes the same changeset there, with the whole history. The scion servers which aren't Gitness can't be the target of a mirror.

## Replace a mirror job

1. Create the variable and the rule, then mirror by hand once.
2. Look at the branch on the other server.
3. Delete the job from `.gitlab-ci.yml`, with its script and its runner.

A job mirrors every push, even when the tests fail. The rule waits for a green pipeline. If this job was the only one, delete the whole file: without any CI/CD, each push is mirrored.

## Export and import

*Export* gives a JSON file with the rules which are ticked, or all of them. *Import* adds them to a project, and a rule for the same branch and repository is replaced.

```json
{
  "kind": "gitness_mirror_rules",
  "mirror_rules": [
    {
      "enabled": true,
      "branch": "main",
      "protocol": "git",
      "git": "https://$$CREDS@github.com/example/shop.git",
      "variable": "MIRROR_CREDENTIALS",
      "target_branches": []
    }
  ]
}
```

`enabled`, `branch`, `protocol` and `target_branches` are optional. Without `branch`, it's the default one of the project. The file has the name of the variable, never its value.

## On the command line

```shell
gitness mirror-rule ls
gitness mirror-rule create --branch main --git https://github.com/example/shop.git --variable MIRROR_CREDENTIALS
gitness mirror-rule update 4 --target-branch main,stable
gitness mirror-rule run 4        # now; --force when the pipeline isn't green
gitness mirror-rule export > mirrors.json
gitness mirror-rule import mirrors.json --project team/other
```

The [API](./api.md) has the same routes, under `/v1/projects/:id/mirror-rules`. The maintainers of the project can use them, but not the AI assistant.

## When it fails

| Message | What to do |
|---|---|
| The branch isn't protected | Protect it in *Settings > Repository* |
| The variable doesn't exist for all the environments | Create it with the scope *All* (`*`) |
| The variable must be `USERNAME:PASSWORD` | Add the username before the token, with a colon |
| The repository refuses the credentials | Check the token: its expiry date and its scopes |
| The repository refuses the push | The branch is protected there. Allow the force push on it, or unprotect it |
| This repository isn't a scion project | Choose the protocol `git` |
| This repository is on the local network | An administrator has to allow the requests to the local network |
