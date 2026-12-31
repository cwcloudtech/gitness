---
title: "Configuration : les variables d'environnement"
sidebar_label: "Configuration"
description: "Toutes les variables d'environnement de Gitness et leur valeur par défaut : base, adresses, stockage, S3, sécurité, IA. Il n'y a pas de fichier de configuration."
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
| `GITNESS_SIGNUP_ENABLED` | vide | `true` ou `false` permet ou non à n'importe qui de créer un compte. Vide : le réglage de l'administration, [avec le rôle des nouveaux comptes](sign-in.md#sign-up) |
| `GITNESS_NOINDEX` | `true` | Demande aux moteurs de recherche de ne pas indexer l'instance, tant qu'un administrateur n'a pas choisi dans [*Apparence*](./appearance.md#search-engines) |
| `GITNESS_SESSION_TTL_HOURS` | `336` | Durée de vie d'une session |
| `GITNESS_ALLOW_LOCAL_WEBHOOKS` | `false` | Permet aux webhooks et à la [synchronisation](./synchronize.md) d'atteindre le réseau local |
| `GITNESS_REGISTRY` | aucun | Adresse d'un autre registre de conteneurs, donnée aux jobs dans `CI_REGISTRY` à la place de [celui de Gitness](./registry.md) |
| `GITNESS_PACKAGE_MAX_MB` | `5120` | Taille maximale d'un fichier dans le [registre de paquets](./registry.md#packages) |
| `GITNESS_PAGES_URL` | aucun | Adresse des [sites de Pages](./pages.md#install), comme `https://pages.example.com` : chaque groupe a son sous-domaine. Sans elle, ils sont publiés mais pas servis |
| `GITNESS_PAGES_NAMESPACE_IN_PATH` | `false` | [Un seul hôte](./pages.md#one-host) pour tous ces sites, avec le groupe dans le chemin. Seuls ceux que tout le monde peut lire sont alors servis |
| `GITNESS_CORS_ALLOWED_ORIGINS` | aucun | Autres sites dont les pages peuvent appeler l'API, séparés par des virgules |
| `GITNESS_TRUSTED_PROXY` | aucun | Reverse proxys qui joignent directement l'API et dont l'en-tête `X-Real-Ip` est cru, séparés par des virgules. Les réseaux privés le sont toujours |
| `GITNESS_AUDIT_ENABLED`, `GITNESS_IP_GUARD_ENABLED`... | | Voir [Audit trail et adresses IP](audit.md) |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` ou `error` |
| `PORT` | `8080` | Port HTTP de l'API |
| `DISCORD_TOKEN` | vide | Webhook Discord (`id/token`) des [messages de l'instance](./observability.md), comme chaque démarrage, quand Discord n'est pas réglé dans l'administration |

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

## Stockage objet

Sans aucune de ces variables, tous les fichiers sont sur le disque. Avec un bucket, les avatars et les fichiers joints, les objets LFS, les artefacts, les journaux des jobs terminés et les [sauvegardes](./backup.md) vont dans un stockage qui a une API S3 : AWS, MinIO, Scaleway, OVHcloud, Ceph...

**Les dépôts git restent toujours sur le disque.** Ceux des projets scion peuvent aller dans un bucket, avec [les paramètres d'un groupe ou d'un projet](./scion.md#le-stockage-dans-un-bucket) et non avec ces variables. Git a besoin d'un vrai système de fichiers : des verrous, des renommages faits d'un coup, et des lectures n'importe où dans de gros fichiers. Ne montez pas un bucket comme un dossier (s3fs, Mountpoint...) pour `GITNESS_REPOS_PATH` : les dépôts seraient lents, et pourraient être abîmés. Le dossier des données a aussi le journal d'un job repris de GitLab alors qu'il tournait, et les fichiers en cours de réception.

| Variable | Défaut | |
|---|---|---|
| `GITNESS_S3_BUCKET` | aucun | Le bucket, qui doit exister, ou un dossier dedans : `mon-bucket/gitness` |
| `GITNESS_S3_ENDPOINT` | `https://s3.amazonaws.com` | Adresse du stockage |
| `GITNESS_S3_REGION` | `us-east-1` | |
| `GITNESS_S3_ACCESS_KEY`, `GITNESS_S3_SECRET_KEY` | aucun | Sans elles, celles d'AWS : `AWS_ACCESS_KEY_ID` et `AWS_SECRET_ACCESS_KEY`, ou le rôle de la machine ou du pod |
| `GITNESS_S3_PATH_STYLE` | `auto` | `true` : le bucket est dans le chemin des adresses, `false` : dans le nom de l'hôte. `auto` convient à AWS et à la plupart des autres |
| `GITNESS_S3_UPLOADS` | `<GITNESS_S3_BUCKET>/uploads` | Un autre bucket (ou `bucket/dossier`) pour ces fichiers, ou `off` pour les garder sur le disque |
| `GITNESS_S3_LFS` | `<GITNESS_S3_BUCKET>/lfs-objects` | Pareil, pour Git LFS |
| `GITNESS_S3_ARTIFACTS` | `<GITNESS_S3_BUCKET>/artifacts` | Pareil, pour les artefacts et les journaux des jobs |
| `GITNESS_S3_BACKUPS` | `<GITNESS_S3_BUCKET>/backups` | Pareil, pour les sauvegardes |
| `GITNESS_S3_WRITE` | `true` | `false` : les nouveaux fichiers vont sur le disque, et ceux du bucket sont toujours lus. C'est le chemin du [retour](#déplacer-les-fichiers) |

Gardez le bucket privé : personne d'autre que Gitness n'a besoin de le lire. Les fichiers passent par l'API, qui vérifie les droits : les utilisateurs ne reçoivent jamais une adresse du bucket. La clé doit pouvoir lister le bucket, et lire, écrire et supprimer ses objets.

Quand le stockage ne répond pas, git et les pages continuent de marcher, mais pas ces fichiers. Au démarrage, les journaux disent quels emplacements sont utilisables (`object storage`) et lesquels ne le sont pas.

### Déplacer les fichiers

La base sait où est chaque fichier. Quand un bucket est configuré, les nouveaux fichiers y vont, et les anciens sont toujours lus sur le disque. Pour les déplacer aussi, avec le jeton d'un administrateur :

```shell
gitness admin storage move
gitness admin storage show
```

Ou `POST /v1/storage/move` et `GET /v1/storage`. Le déplacement continue dans le serveur pendant qu'on se sert de Gitness. Un fichier quitte le disque une fois qu'il est dans le bucket. Si le serveur s'arrête, le déplacement reprend à son retour. S'il finit en `failed`, les journaux disent quels fichiers n'ont pas pu être déplacés : lancez-en un autre. `missing` compte les fichiers que la base connaît mais qui n'ont pas été trouvés.

Le déplacement va toujours là où vont les nouveaux fichiers. Pour revenir sur le disque, mettez `GITNESS_S3_WRITE` à `false`, lancez un déplacement, puis retirez le bucket de la configuration une fois que `bucket_files` est à 0 partout.

Les fichiers joints des groupes et des snippets, que GitLab a et que Gitness ne montre pas, restent où ils sont.

## SSH

| Variable | Défaut | |
|---|---|---|
| `GITNESS_SSH_PORT` | `2222` | Le port d'écoute |
| `GITNESS_SSH_PUBLIC_PORT` | `22` | Celui que voient les utilisateurs dans les adresses de clone |
| `GITNESS_SSH_HOST` | l'hôte de `GITNESS_EXTERNAL_URL` | L'hôte qu'ils voient |
| `GITNESS_SSH_HOST_KEY_DIR` | `…/gitness/ssh` | Les clés d'hôte, créées s'il n'y en a pas |

## Scion

Pour les [projets scion](./scion.md), qui se travaillent avec un client scion, ou avec git.

| Variable | Défaut | |
|---|---|---|
| `GITNESS_SCION_URL` | protocole et hôte de `GITNESS_EXTERNAL_URL` | L'adresse des clients scion : `https://` et un hôte, sans chemin |
| `GITNESS_SCION_S3_ALLOW_PRIVATE_NETWORK` | `true` | `false` : les [buckets donnés par les propriétaires](./scion.md#le-stockage-dans-un-bucket) ne peuvent pas avoir une adresse privée. À mettre quand les propriétaires ne sont pas des personnes de confiance |
| `GITNESS_SCION_CACHE_PATH` | `gitness-scion-cache` dans le dossier temporaire | Où une instance [garde ce qu'elle a lu dans les buckets](./scion.md#la-copie-sur-le-disque). Il faut un dossier par instance |
| `GITNESS_SCION_CACHE_MB` | `2048` | Le maximum qu'elle y garde, en Mo. `0` : rien |
| `GITNESS_SCION_ZSTD_CACHE_MB` | `1024` | Le maximum qu'elle y garde de fichiers [compressés pour les clients scion](./scion.md#la-copie-sur-le-disque), en Mo et en plus de l'autre. `0` : les fichiers sont envoyés sans compression |

Les clients parlent gRPC sur HTTPS. Un reverse proxy placé devant Gitness doit leur garder HTTP/2, ce que nginx fait avec `grpc_pass` :

```nginx
location /scion.v1. {
    grpc_pass grpc://127.0.0.1:3000;
    grpc_set_header Host $host;
    grpc_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    grpc_set_header X-Forwarded-Proto https;
    grpc_read_timeout 1h;
    grpc_send_timeout 1h;
}
```

Il faut `http2 on;` dans ce `server`, et `client_max_body_size 0;` comme pour git. Le reste de Gitness et les projets git fonctionnent sans cela.

## Interface

Pour l'image `ui`.

| Variable | Défaut | |
|---|---|---|
| `GITNESS_API_UPSTREAM` | `api:8080` | L'API |
| `GITNESS_EXTERNAL_URL` | `http://localhost:3000` | Pour les aperçus de liens et les moteurs de recherche |
| `GITNESS_TRUSTED_PROXY` | `127.0.0.1` | Adresse ou réseau de votre reverse proxy, dont l'en-tête `X-Forwarded-For` est cru |

## Autres réglages

- [Connexion](./sign-in.md) : `GITNESS_OIDC_*`, `GITNESS_SAML_*`, `GITNESS_OTP_KEY_BASE`
- [IA](./ai.md) : `GITNESS_AI_*`
- [Observabilité](./observability.md) : `GITNESS_OTEL_*`
