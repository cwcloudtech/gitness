---
title: "Observabilité : métriques, logs, traces et messageries"
sidebar_label: "Métriques, logs, traces et messageries"
description: "Surveillez une instance Gitness : état de santé, métriques Prometheus, traces OpenTelemetry, logs structurés et messages sur Discord, Slack et d'autres."
tags:
  - gitness
  - observability
---

# Métriques, logs, traces et messageries

## Santé

| Adresse | |
|---|---|
| `/v1/health` | `{"status": "ok"}` |
| `/v1/manifest` | Version et commit de l'image déployée |
| `/-/liveness` | Le processus répond |
| `/-/readiness` | La base de données répond aussi, sinon 503 |

## Métriques

`gitness-api` donne des métriques Prometheus sur `/metrics`, sur son propre port (8080). L'interface ne les publie pas : Prometheus doit atteindre l'API directement.

| Métrique | |
|---|---|
| `gitness_http_requests_total` | Requêtes, par route, méthode et statut |
| `gitness_http_request_duration_seconds` | Temps de réponse |
| `gitness_ai_tokens_total` | Tokens consommés par l'assistant IA |

Un administrateur les voit aussi dans *Administration > Vue d'ensemble*, une ligne par série, avec une recherche et un filtre par label (`method=GET`, `status=500`…). Deux valeurs du même label montrent les deux ; deux labels différents, seulement les séries qui ont les deux. Un histogramme montre son nombre de mesures et leur moyenne.

Ce tableau est celui de l'instance de l'API qui répond, depuis son démarrage. Avec [plusieurs instances](./scaling.md), seul Prometheus les a toutes, et le passé.

La même liste est sur `GET /v1/admin/metrics`, et dans la ligne de commande : `gitness admin metrics ls --search http --label status=500`.

Le runner a ses propres métriques, sur le port 9252.

## OpenTelemetry

```shell
GITNESS_OTEL_ENDPOINT=http://collector:4317
# otlp/grpc (par défaut) ou otlp/http
GITNESS_OTEL_PROTO=otlp/grpc
```

Les traces, les métriques et les logs partent vers ce collecteur. Sans adresse, rien n'est envoyé.

## Logs

Un objet JSON par ligne, sur la sortie standard. Chaque requête a un identifiant, `cid`, qui est aussi dans l'en-tête `X-Cid` de la réponse. Il est aussi dans le corps des erreurs (`cid`), et l'interface l'affiche avec chaque erreur : *CID: 961bfdf44af4fb3c*. Quand quelque chose casse sur le serveur, l'utilisateur ne voit que cet identifiant : cherchez-le dans les logs pour trouver la cause. Les [messageries de l'instance](#discord-slack-and-other-chats) reçoivent la cause avec lui, sans les mots de passe qu'une adresse peut contenir. Choisissez un canal que seuls les administrateurs lisent.

## Discord, Slack et les autres messageries {#discord-slack-and-other-chats}

Un administrateur règle les messageries de l'instance dans *Administration > Intégrations*, et un mainteneur celles d'un projet dans *Paramètres > Intégrations*. Créez un webhook entrant dans la messagerie, puis collez son adresse. *Tester* envoie un message tout de suite.

| Messagerie | Nom dans l'API |
|---|---|
| Discord | `discord` |
| Slack | `slack` |
| Mattermost | `mattermost` |
| Microsoft Teams | `microsoft-teams` |
| Google Chat | `hangouts-chat` |
| Webex | `webex-teams` |
| Pumble | `pumble` |

Les messageries de l'instance reçoivent deux sortes de messages :

- ceux de l'instance : chaque démarrage de l'API avec sa version, connexions, nouveaux comptes, projets, groupes et releases, erreurs, bannissements, début et résultat des [sauvegardes](./backup.md), e-mails en échec, tokens consommés par l'IA,
- les événements cochés (pushs, tickets, merge requests, commentaires, pipelines, début et résultat des [bumps](./bump-rules.md) et des [mirrors](./mirror-rules.md)) de **tous les projets** sans réglages à eux, y compris les projets privés. Décochez-les tous pour ne recevoir que les messages de l'instance.

Comme dans GitLab, un projet utilise ses propres réglages, sinon ceux du groupe le plus proche, sinon ceux de l'instance. Un projet peut aussi désactiver une messagerie, ou revenir aux réglages hérités. Les intégrations qui viennent de GitLab continuent de marcher. Les réglages d'un groupe sont lus, mais Gitness n'a pas de page pour les changer.

L'adresse d'un webhook est un secret : elle est chiffrée dans la base de données, et ni l'interface ni l'API ne la redonnent. Une adresse du réseau local est refusée, sauf si `GITNESS_ALLOW_LOCAL_WEBHOOKS` vaut `true`.

```shell
curl --request PUT --header "PRIVATE-TOKEN: <token>" \
  --data-urlencode "webhook=https://hooks.slack.com/services/..." \
  "https://gitness.example.com/v1/admin/integrations/slack"
```

:::note
Si Discord n'est pas réglé dans l'administration, les messages de l'instance utilisent la variable [`DISCORD_TOKEN`](./configuration.md), si elle est définie. Parmi les événements des projets, seuls les bumps et les mirrors l'utilisent. Le réglage de l'administration l'emporte, même quand il désactive Discord.
:::
