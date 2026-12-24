---
tags:
  - gitness
---

# Configuration

Gitness n'a aucun fichier de configuration : tout est dans des variables d'environnement. Celles du runner sont dans [sa page](./runners.md), celles de la ligne de commande dans [la sienne](./cli.md).

## Réglages principaux

| Variable | Défaut | |
|---|---|---|
| `GITNESS_EXTERNAL_URL` | `http://localhost:3000` | Adresse publique de l'interface, de l'API et de git en HTTP |
| `GITNESS_DB_KEY_BASE` | aucun, **obligatoire** | Au moins 32 caractères. Elle chiffre les jetons et les variables de CI : `openssl rand -hex 64`, ou le `db_key_base` du GitLab que vous reprenez |
| `GITNESS_ADMIN_USERNAME`, `GITNESS_ADMIN_EMAIL`, `GITNESS_ADMIN_PASSWORD` | aucun (`admin`, `admin@example.com`, `changeit` dans `.env.example`) | Un administrateur, créé au démarrage quand les trois sont définies et que ni le nom d'utilisateur ni l'adresse ne sont ceux d'un compte. Un compte existant ne change jamais : ni son mot de passe, ni ses droits. Au moins 8 caractères pour le mot de passe |
| `GITNESS_ROOT_USERNAME`, `GITNESS_ROOT_EMAIL`, `GITNESS_ROOT_PASSWORD` | `root`, `admin@example.com`, tiré au sort et écrit dans les logs | Le premier administrateur, seulement s'il n'y en a toujours aucun |
| `GITNESS_SIGNUP_ENABLED` | vide | `true` ou `false` permet ou non à n'importe qui de créer un compte. Vide : le réglage de l'administration |
| `GITNESS_SESSION_TTL_HOURS` | `336` | Durée de vie d'une session |
| `GITNESS_ALLOW_LOCAL_WEBHOOKS` | `false` | Permet aux webhooks d'atteindre le réseau local |
| `GITNESS_REGISTRY` | aucun | Adresse de votre registre de conteneurs, donnée aux jobs dans `CI_REGISTRY` |
| `GITNESS_CORS_ALLOWED_ORIGINS` | aucun | Autres sites dont les pages peuvent appeler l'API, séparés par des virgules |
| `GITNESS_TRUSTED_PROXY` | aucun | Reverse proxys qui joignent directement l'API et dont l'en-tête `X-Real-Ip` est cru, séparés par des virgules. Les réseaux privés le sont toujours |
| `GITNESS_AUDIT_ENABLED`, `GITNESS_IP_GUARD_ENABLED`... | | Voir [Audit trail et adresses IP](audit.md) |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` ou `error` |
| `PORT` | `8080` | Port HTTP de l'API |

## Base de données

PostgreSQL 13 ou plus récent.

| Variable | Défaut |
|---|---|
| `POSTGRES_HOST` | `localhost` |
| `POSTGRES_PORT` | `5432` |
| `POSTGRES_USER` | `gitness` |
| `POSTGRES_PASSWORD` | `gitness` |
| `POSTGRES_DB` | `gitness` |
| `POSTGRES_SSLMODE` | `disable` |
| `POSTGRES_POOL_SIZE` | `20` |

## Fichiers

Les valeurs par défaut sont les dossiers d'un GitLab Omnibus.

| Variable | Défaut | |
|---|---|---|
| `GITNESS_DATA_PATH` | `/var/opt/gitlab` | Les suivants sont dedans |
| `GITNESS_REPOS_PATH` | `…/git-data/repositories` | Dépôts et wikis |
| `GITNESS_ARTIFACTS_PATH` | `…/gitlab-rails/shared/artifacts` | Artefacts et journaux de jobs archivés |
| `GITNESS_BUILDS_PATH` | `…/gitlab-ci/builds` | Journaux des jobs en cours |
| `GITNESS_UPLOADS_PATH` | `…/gitlab-rails/uploads` | Avatars et fichiers joints |
| `GITNESS_LFS_PATH` | `…/gitlab-rails/shared/lfs-objects` | Git LFS |
| `GITNESS_BACKUP_DIR` | `…/backups` | Les [sauvegardes](./backup.md) |
| `GITNESS_UID`, `GITNESS_GID` | le propriétaire des dépôts | Le compte que prend Gitness |

Avec Docker Compose, `GITNESS_DATA` est le dossier de la **machine** qui est monté sur `/var/opt/gitlab`.

## SSH

| Variable | Défaut | |
|---|---|---|
| `GITNESS_SSH_PORT` | `2222` | Le port d'écoute |
| `GITNESS_SSH_PUBLIC_PORT` | `22` | Celui que voient les utilisateurs dans les adresses de clone |
| `GITNESS_SSH_HOST` | l'hôte de `GITNESS_EXTERNAL_URL` | L'hôte qu'ils voient |
| `GITNESS_SSH_HOST_KEY_DIR` | `…/gitness/ssh` | Les clés d'hôte, créées s'il n'y en a pas |

## Interface

Pour l'image `ui`.

| Variable | Défaut | |
|---|---|---|
| `GITNESS_API_UPSTREAM` | `api:8080` | L'API |
| `GITNESS_EXTERNAL_URL` | `http://localhost:3000` | Pour les aperçus de liens et les moteurs de recherche |
| `GITNESS_TRUSTED_PROXY` | `127.0.0.1` | Adresse ou réseau de votre reverse proxy, dont l'en-tête `X-Forwarded-For` est cru |

## Autres réglages

- [Connexion](./sign-in.md) : `GITNESS_OIDC_*`, `GITNESS_OTP_KEY_BASE`
- [IA](./ai.md) : `GITNESS_AI_*`
- [Observabilité](./observability.md) : `GITNESS_OTEL_*`, `DISCORD_TOKEN`
