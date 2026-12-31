---
title: "API REST v4 et webhooks, compatibles avec GitLab"
sidebar_label: "API et webhooks"
description: "Gitness répond à l'API REST v4 de GitLab : mêmes routes, mêmes paramètres, mêmes jetons. Comment l'appeler, recevoir ses webhooks, et ce que couvre GraphQL."
tags:
  - gitness
  - API
---

# API et webhooks

## API REST

C'est l'API REST de GitLab, version 4 : mêmes routes, mêmes paramètres, mêmes réponses, mêmes en-têtes de pagination. Les clients faits pour GitLab marchent en changeant leur adresse.

```shell
curl -H "Private-Token: <jeton>" https://git.example.com/api/v4/projects
```

La documentation de toutes les routes, avec leurs contenus, est sur `/api-docs`, et le document OpenAPI sur `/openapi.json`. Ce site présente [celles de gitness.cwcloud.tech](./rest-api.mdx). Sur le port de l'API elle-même, la documentation est sur `/`.

| Identifiant | En-tête |
|---|---|
| Jeton d'accès personnel, de projet ou de groupe | `Private-Token: <jeton>`, `Authorization: Bearer <jeton>` ou `X-Api-Key: <jeton>` |
| Jeton d'un job de CI | `Job-Token: <CI_JOB_TOKEN>` |

Ce que GitLab n'a pas est sous `/v1` : sessions, MFA, IA, santé. Un contenu JSON n'y a pas besoin de son `Content-Type`. Sous `/api/v4` si, comme dans GitLab : sans lui, `curl -d` envoie un formulaire.

## Webhooks

Mêmes événements, mêmes contenus et mêmes en-têtes (`X-Gitlab-Event`, `X-Gitlab-Token`) que GitLab : pushs, tags, tickets, commentaires, merge requests, wiki, pipelines, jobs, déploiements, releases.

Un webhook qui échoue est retenté. Ses derniers envois sont dans *Paramètres > Webhooks*, où vous pouvez les renvoyer.

:::info
Par défaut, un webhook ne peut pas atteindre le réseau local. `GITNESS_ALLOW_LOCAL_WEBHOOKS=true` le permet.
:::

## GraphQL

Il n'y a pas d'API GraphQL.
