---
title: "Installer Gitness avec Docker Compose ou Kubernetes"
sidebar_label: "Installer Gitness"
description: "Installez Gitness, un GitLab auto-hébergé et plus léger, avec Docker Compose, sur Kubernetes avec Helm ou sur CWCloud. Ajoutez un runner, puis mettez à jour."
tags:
  - gitness
  - docker
  - kubernetes
  - cwcloud
---

# Installer Gitness

:::info
Vous avez déjà un GitLab ? Suivez plutôt [le tutoriel de migration](./migrate-from-gitlab.md).
:::

## Avec Docker Compose

```shell
git clone https://gitness.cwcloud.tech/oss/gitness.git
cd gitness
```

Créez un fichier `.env`. Les variables qui n'y sont pas ont [une valeur par défaut](./configuration.md) :

```shell
# openssl rand -hex 64 : elle chiffre les jetons et les variables de CI, ne la perdez jamais
GITNESS_DB_KEY_BASE=<une longue clé aléatoire>

GITNESS_EXTERNAL_URL=https://git.example.com
GITNESS_SSH_PUBLIC_PORT=2222

GITNESS_ADMIN_USERNAME=admin
GITNESS_ADMIN_EMAIL=vous@example.com
GITNESS_ADMIN_PASSWORD=<un mot de passe>
POSTGRES_PASSWORD=<un autre mot de passe>
```

Avec les images publiées :

```shell
docker compose pull
docker compose up -d --no-build
```

Ou avec des images construites depuis les sources :

```shell
docker compose up -d --build
```

| Service | Rôle | Port |
|---|---|---|
| `db` | PostgreSQL 17 | |
| `flyway` | Crée et met à jour les tables, puis s'arrête | |
| `api` | API, git en HTTP et SSH, tâches de fond | 8080, et 2222 pour SSH |
| `ui` | L'interface, qui transmet tout le reste à l'API | 3000 |

Connectez-vous sur le port 3000 avec `admin` et votre mot de passe. L'interface écoute en HTTP : placez votre reverse proxy habituel devant pour le HTTPS, et donnez son adresse dans `GITNESS_TRUSTED_PROXY` pour que les logs aient la vraie adresse des visiteurs. Les administrateurs ont une entrée *Administration* à la fin de la barre latérale, sur toutes les pages.

### Ajouter un runner

Créez un runner dans *Administration > Runners > Nouveau runner*, écrivez son jeton dans `.env`, puis démarrez-le :

```shell
GITNESS_RUNNER_TOKEN=glrt-...
```

```shell
docker compose --profile runner up -d
```

:::warning
Ce runner utilise le socket Docker de la machine : la personne qui écrit un pipeline peut en prendre le contrôle. Mettez le runner sur une autre machine si vous ne faites pas confiance à tout le monde. Voir [les runners](./runners.md).
:::

### Choisir les images

Les images publiées sont dans le registre public `rg.fr-par.scw.cloud/gitness-rricsn` : `gitness-api`, `gitness-ui`, `gitness-runner` et `gitness-doc` (ce site). Sans rien dans `.env`, le tag est `latest`. Pour rester sur une version, ou utiliser votre propre registre :

```shell
CI_REGISTRY=rg.fr-par.scw.cloud/gitness-rricsn
GITNESS_API_VERSION=0.0.2
GITNESS_UI_VERSION=0.0.2
GITNESS_RUNNER_VERSION=0.0.2
```

Chaque image a sa propre version, car seules celles qui changent sont publiées. Les migrations sont dans l'image de l'API : elles vont toujours avec sa version.

Pour mettre à jour, relancez les deux commandes `pull` et `up`.

## Sur Kubernetes

Le chart Helm est dans le dossier `helm` :

```yaml
# values-prod.yaml
image:
  repository: rg.fr-par.scw.cloud/gitness-rricsn
external_url: https://git.example.com
api:
  tag: 0.0.1
  db_key_base: <une longue clé aléatoire>
  admin:
    username: admin
    email: vous@example.com
    password: <un mot de passe>
  ssh:
    type: LoadBalancer
ui:
  tag: 0.0.1
  trusted_proxy: 10.0.0.0/8
db:
  password: <un mot de passe>
ingress:
  enabled: true
  class: nginx
  host: git.example.com
  tls_secret: git-tls
```

```shell
helm upgrade --install gitness ./helm -n gitness --create-namespace -f values-prod.yaml
```

- `db.enabled: false` et `db.host` utilisent votre propre PostgreSQL, à partir de la version 13.
- `storage.existing_claim` monte un volume existant. Plusieurs répliques de l'API demandent un volume `ReadWriteMany`, voir [plusieurs instances](./scaling.md).
- `storage.s3.bucket`, avec ses `endpoint`, `region`, `access_key` et `secret_key`, met les fichiers dans un [stockage objet](./configuration.md#stockage-objet). Les dépôts restent sur le volume.
- `runner.enabled: true` et `runner.token` lancent les jobs dans des pods du même namespace.

## La place sur le disque

En plus des données, chaque instance de l'API garde des copies des [projets scion](./scion.md#la-copie-sur-le-disque) dans son dossier temporaire, pour répondre plus vite :

| | Au maximum | Variable |
|---|---|---|
| Packs lus dans un bucket | 2 Go | `GITNESS_SCION_CACHE_MB` |
| Fichiers compressés pour les clients scion | 1 Go | `GITNESS_SCION_ZSTD_CACHE_MB` |

Prévoyez donc **3 Go par instance** quand des projets scion sont dans un bucket, et 1 Go quand ils sont sur le disque. Sans aucun projet scion, rien n'y est écrit. [Les deux tailles se changent](./configuration.md#scion), et `0` ne garde rien.

Sur Kubernetes, c'est le stockage éphémère du pod. Si vous le limitez dans `api.resources`, laissez plus que ces 3 Go : un pod qui dépasse sa limite est expulsé.

## Sur CWCloud

Sur [CWCloud](https://console.cwcloud.tech), Gitness est un environnement du [déploiement en tant que service (DaaS)](https://www.cwcloud.tech/fr/docs/tutorials/daas) : la machine, son nom de domaine et le déploiement sont faits pour vous.

1. Sur le tableau de bord de la console, choisissez **gitness** dans *Environnements disponibles*.
2. Donnez un nom à l'instance, puis choisissez son projet git, sa taille, sa zone de disponibilité et sa zone DNS.

Ou avec la [ligne de commande de CWCloud](https://www.cwcloud.tech/fr/docs/tutorials/cli/public) :

```shell
cwc instance create -n my-gitness -e gitness -t <instance_type> -p <project_name> -z <zone>
```

L'instance reste la vôtre : ses scripts de déploiement sont dans votre projet git, et chaque changement que vous y poussez est déployé par son pipeline.

## Mettre à jour

Récupérez la nouvelle version, puis relancez : les migrations passent avant le démarrage de l'API.

```shell
git pull
docker compose up -d --build
```

## Sauvegarder

L'API écrit une sauvegarde des dépôts, des fichiers joints, des objets LFS, de la base et des secrets : voir [Sauvegarder et restaurer](./backup.md).
