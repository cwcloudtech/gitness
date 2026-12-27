---
title: "Tutorial: CI/CD secrets in Vault or OpenBao"
sidebar_label: "Secrets in Vault"
description: "Connect Gitness to HashiCorp Vault or OpenBao: the CI/CD variables hold a path, and the jobs of the protected branches get the secret."
tags:
  - gitness
  - CI/CD
  - Vault
  - OpenBao
---

# Secrets in Vault or OpenBao

Your secrets are already in [HashiCorp Vault](https://www.vaultproject.io) or in [OpenBao](https://openbao.org). Rather than copying them in the CI/CD variables, write where they are: Gitness reads them when a job starts. A secret which changes in Vault is up to date in the next job.

It's the same as this lookup of Ansible, without any token in the jobs:

```yaml
"{{ lookup('hashi_vault', 'secret=/secrets/team/shop:access_key token=... url=...') }}"
```

## 1. Connect Vault

An administrator does it once for the whole instance: *Admin area > Vault > Set up*.

| Field | Example | |
|---|---|---|
| Address | `https://vault.example.com` | The API of Gitness has to reach it, not the runners |
| Root token | | It's encrypted in the database, and never shown again |
| Accept a certificate which can't be checked | | For a certificate you signed yourself |
| Let the maintainers use it in their variables | | See below |

The address and the token are tried before they are saved. *Test* tries them again.

:::warning
A root token reads **everything** in Vault, for all the projects. So only the administrators choose which variables read Vault. The maintainers of the project or of the group can then change the path of such a variable: only add one where you trust them with every secret. With *Let the maintainers use it in their variables*, any maintainer can add some, even in a project of their own. Any other token works too, such as one whose policy only reads `secrets/*`: it's safer.
:::

Gitness doesn't renew the token: choose one which doesn't expire, or change it in time.

## 2. Write a path in a variable

Create a CI/CD variable in a project, in a group or in the instance, and choose the source **Path in Vault**:

```text
/secrets/team/shop:access_key
```

It's the path of the secret from the root, with a `/` first, then a colon and the name of the entry. Here, the entry `access_key` of the secret `secrets/team/shop`.

- **It's always protected**: only the jobs of the protected branches and of the protected tags get it. In the others, it doesn't exist.
- **It's always masked and hidden**: the secret is masked in the logs, and never shown in Gitness. The path isn't a secret: the settings of the project or of the group always show it, and whoever manages the variables can change it.
- The `$` of a secret aren't expanded.
- The type *File* and the environments work as for the other variables.
- An entry which isn't a text, such as a list, is given in JSON.

Both versions of the KV engine work. With version 2, write the path with or without `data/`: `/secrets/team/shop:access_key` or `/secrets/data/team/shop:access_key`. The job gets the last version of the secret.

## 3. Use it

```yaml
deploy:
  script:
    - ./deploy.sh "$ACCESS_KEY"
  rules:
    - if: $CI_COMMIT_REF_PROTECTED == "true"
```

Gitness reads the secret when a runner takes the job, once for each path, and only gives it to this runner. It's never written in the database.

The pipeline is created before that: in `rules`, in the name of an environment or of a resource group, the variable is the **path**, not the secret.

The [bump rules](./bump-rules.md) and the [mirror rules](./mirror-rules.md) can also use such a variable for their credentials. The secret must be `USERNAME:PASSWORD`.

## Browse and change the secrets

*Admin area > Vault* also shows the secrets of the KV engines, for the **administrators only**. The maintainers never have it, even when they can use Vault in their variables.

![The folders and the secrets of Vault, in the admin area](/img/screenshots/en/vault-folder.webp)

- Open the folders down to a secret. Its values are hidden until you choose *Reveal values*.
- Add, change or delete an entry: the others stay as they are. With version 2 of the KV engine, each change makes a new version, and Gitness refuses to write over a change made by somebody else in the meantime.
- *New secret* makes the folders of its path too.
- *Delete secret* deletes it with **all its versions**. It can't be undone.
- The button next to a key, and *Copy path* after *Delete*, copy the full path of the entry, such as `/secrets/team/shop:access_key`, ready for a CI/CD variable.

![The entries of a secret, with their values](/img/screenshots/en/vault-secret.webp)

What you can do depends on the token: with one which only reads, the changes are refused. The [audit trail](./audit.md) keeps who opened, changed or deleted which secret, and never its values.

## Share a one-time secret

To give a password to somebody, don't send it in a chat: send a token which reads it **once**, for a limited time. It's the [response wrapping](https://developer.hashicorp.com/vault/docs/concepts/response-wrapping) of Vault.

1. In a secret, *Wrap* shares the entries you choose. *One-time secret*, at the top, shares any text without storing it in the KV engines.
2. Choose when it expires, from 15 minutes to 30 days.

   ![Wrap: the entries to share, and when they expire](/img/screenshots/en/vault-wrap.webp)

3. Send the token. It's shown only once.

   ![The token of the one-time secret, and the command which reads it](/img/screenshots/en/vault-token.webp)

The recipient reads it with *Unwrap*, if they are an administrator of Gitness, or with the command line of Vault, without any account:

```shell
VAULT_ADDR=https://vault.example.com vault unwrap hvs.CAES...
```

With OpenBao, it's `bao unwrap` and `BAO_ADDR`. They have to reach the address of Vault.

In Gitness, *Unwrap* asks for the token, then shows the secret:

![Unwrap: the token to give](/img/screenshots/en/vault-unwrap.webp)

![The secret, once it's unwrapped](/img/screenshots/en/vault-unwrapped.webp)

After that, the token is useless. If it's refused the first time, somebody else has already read the secret: change it.

It's a copy: changing or deleting the secret afterwards doesn't change what was shared.

## Disconnect Vault

*Admin area > Vault > Remove* forgets the address and the token, and **deletes all the variables which read Vault**, in all the projects, the groups and the instance. The dialog tells how many. It can't be undone, and the jobs which need them will fail.

To move to another server, change the address instead: the variables stay.

## With the API or on the command line

```shell
gitness admin vault set --url https://vault.example.com --token ...
gitness admin vault test
gitness variable create --key ACCESS_KEY --value /secrets/team/shop:access_key --vault
```

The administrators can also browse the secrets and share them:

```shell
gitness admin vault secret list /secrets/team/
gitness admin vault secret get /secrets/team/shop
gitness admin vault secret set /secrets/team/shop access_key=... certificate=@cert.pem
gitness admin vault secret wrap /secrets/team/shop --keys access_key --ttl 1h
gitness admin vault secret unwrap hvs.CAES...
```

The commands which show or send a value aren't given to the AI agents by the MCP server of the command line.

In the [API](./api.md), it's the parameter `vault=true` of the CI/CD variables, and the routes under `/v1/admin/vault`. The AI assistant can't reach them.

## When it fails

The job fails at once, and its log tells why.

| Message | What to do |
|---|---|
| Vault can't be reached | Check that the API of Gitness can open this address |
| Vault refuses the token (403) | It has expired, or its policy doesn't read this path |
| Vault has no such secret (404) | Check the path, with the name of the engine first |
| The secret has no entry | Check what is after the colon |
| Vault is sealed or in maintenance (503) | Unseal it, then retry the job |
