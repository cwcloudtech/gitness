---
tags:
  - gitness
  - observability
---

# Métriques, logs, traces et Discord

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

Le runner a ses propres métriques, sur le port 9252.

## OpenTelemetry

```shell
GITNESS_OTEL_ENDPOINT=http://collector:4317
# otlp/grpc (par défaut) ou otlp/http
GITNESS_OTEL_PROTO=otlp/grpc
```

Les traces, les métriques et les logs partent vers ce collecteur. Sans adresse, rien n'est envoyé.

## Logs

Un objet JSON par ligne, sur la sortie standard. Chaque requête a un identifiant, `cid`, qui est aussi dans l'en-tête `X-Cid` de la réponse. Il est aussi dans le corps des erreurs (`cid`), et l'interface l'affiche avec chaque erreur : *CID: 961bfdf44af4fb3c*. Quand quelque chose casse sur le serveur, l'utilisateur ne voit que cet identifiant : cherchez-le dans les logs pour trouver la cause.

## Discord

`DISCORD_TOKEN` est la fin de l'adresse d'un webhook Discord (`<id>/<token>`). Gitness y raconte ce qui se passe sur toute l'instance : connexions, nouveaux comptes, projets, groupes et releases, erreurs, tokens consommés par l'IA.

Pour les pushs, tickets, merge requests, commentaires et pipelines d'un seul projet, utilisez *Paramètres > Intégrations > Discord* dans ce projet. C'est la même intégration que dans GitLab : celles qui existent continuent de marcher.
