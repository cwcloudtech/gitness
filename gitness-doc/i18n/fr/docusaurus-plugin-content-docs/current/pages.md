---
title: "Pages : publier un site depuis un job CI/CD"
sidebar_label: "Pages (sites web)"
description: "Publiez le site ou la documentation d'un projet depuis un job CI/CD, comme avec GitLab Pages : bucket S3, préversions, sites privés, domaines."
tags:
  - gitness
  - pages
  - site statique
  - S3
---

# Pages

Un job publie le site de son projet : une documentation, un rapport, une vitrine. Les fichiers `.gitlab-ci.yml` de GitLab Pages marchent tels quels.

Les sites sont dans un bucket S3, et Gitness les sert lui-même. Il n'y a pas d'autre serveur à installer, et rien sur le disque.

## 1. Choisir le bucket {#bucket}

Un propriétaire le fait une fois, dans *Paramètres > Paquets et registres* d'un projet ou d'un groupe, carte *Pages*. Un projet qui n'a pas le sien suit son groupe le plus proche. Comme pour [les registres](./registry.md), il y a deux façons :

- **donner un bucket** à vous, avec [les mêmes champs](./registry.md#give-a-bucket),
- le faire **créer** par le [fournisseur d'infrastructure](./infrastructure.md), en deux clics.

Ce peut être le bucket des paquets : chacun y a son dossier.

## 2. Publier

Nommez le job `pages`, et mettez le site dans le dossier `public` :

```yaml
pages:
  script:
    - npm ci
    - npm run build   # écrit dans public/
  artifacts:
    paths: [public]
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
```

Une fois le job réussi, le site est en ligne. *Déploiement > Pages* donne son adresse, et dit pourquoi quand il n'a pas pu être publié.

Un job qui a un autre nom a besoin de `pages: true`. Les options sont celles de GitLab :

```yaml
docs:
  script: [mkdocs build]
  pages:
    publish: site            # un autre dossier que public
```

Les jobs connaissent l'adresse de leur site : `$CI_PAGES_URL`, et aussi `$CI_PAGES_DOMAIN` et `$CI_PAGES_HOSTNAME`. Beaucoup de générateurs en ont besoin pour leurs liens.

### Préversions {#previews}

Avec `path_prefix`, un job publie à côté du site, par exemple pour une merge request :

```yaml
preview:
  script: [npm ci, npm run build]
  pages:
    path_prefix: "mr-$CI_MERGE_REQUEST_IID"
    expire_in: 1 week        # 24 heures par défaut, ou never
  environment:
    name: preview/$CI_MERGE_REQUEST_IID
    url: $CI_PAGES_URL
  rules:
    - if: $CI_MERGE_REQUEST_IID
```

### Revenir en arrière

Un site remplacé, ou mis hors ligne, peut être remis pendant 3 jours, dans *Déploiement > Pages* ou avec `gitness pages restore`. Ses fichiers quittent ensuite le bucket. Relancer un ancien job publie aussi son site à nouveau.

## 3. Les adresses {#addresses}

Elles dépendent de [`GITNESS_PAGES_URL`](./configuration.md), qu'un administrateur renseigne. Avec `https://pages.example.com` :

| Projet | Site |
|---|---|
| `acme/shop` | `https://acme.pages.example.com/shop/` |
| `acme/team/shop` | `https://acme.pages.example.com/team/shop/` |
| `acme/acme.pages.example.com` | `https://acme.pages.example.com/` |

Comme avec GitLab :

- `/about` montre `about.html`, et un dossier montre son `index.html`,
- un fichier `404.html` est la page des adresses qui n'existent pas,
- un fichier `_redirects` redirige ou réécrit, avec `:name`, `*` et `:splat` :

```text
/old          /new                 301
/blog/*       /articles/:splat     302
/app/*        /app/index.html      200
```

## 4. Qui peut le lire {#access}

Dans *Déploiement > Pages*, ou dans les paramètres généraux du projet :

| Choix | Qui |
|---|---|
| Tout le monde, même sans compte | N'importe qui, même quand le projet est privé |
| Toute personne ayant accès | Ceux qui voient le projet : n'importe qui pour un projet public |
| Seulement les membres du projet | Les membres |
| Désactivé | Personne |

Un nouveau site est pour ceux qui voient le projet quand il est public, sinon pour les membres.

Un site privé demande de se connecter à Gitness, puis on y revient. Les droits sont vérifiés à chaque page : quelqu'un qui quitte le projet ne peut plus le lire. Un administrateur peut fermer tous les sites aux visiteurs sans compte, avec le réglage `force_pages_access_control` de GitLab.

## 5. Votre propre domaine {#domains}

Un mainteneur l'ajoute dans *Déploiement > Pages* :

1. Dans le DNS, faites mener le domaine au même endroit que `pages.example.com` : un `CNAME`, ou un `A` à la racine d'un domaine.
2. Ajoutez l'enregistrement `TXT` que la page montre. Il prouve que le domaine est à vous.
3. Cliquez sur **Vérifier**.

Gitness vérifie l'enregistrement chaque semaine, et ne sert plus le domaine quand il a disparu. Un domaine qui n'est pas prouvé en 7 jours est retiré.

Le certificat est dans le proxy devant Gitness : Gitness n'en garde aucun.

## L'installer {#install}

Pour l'administrateur de l'instance.

1. Choisissez un domaine qui n'a rien d'autre : `pages.example.com`. Pas l'hôte de Gitness, et de préférence pas un de ses sous-domaines : les scripts des sites viennent de vos utilisateurs.
2. Dans le DNS, faites mener `pages.example.com` et `*.pages.example.com` à votre proxy.
3. Renseignez `GITNESS_PAGES_URL=https://pages.example.com`, et redémarrez l'API.
4. Dans le proxy, envoyez ces hôtes à l'**API**, port 8080, avec leur en-tête `Host`. Les autres vont toujours à l'interface.

Avec nginx et un certificat wildcard :

```nginx
server {
  listen 443 ssl;
  server_name pages.example.com *.pages.example.com;
  ssl_certificate     /etc/ssl/pages.example.com.pem;
  ssl_certificate_key /etc/ssl/pages.example.com.key;

  location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $http_host;
    proxy_set_header X-Real-Ip $remote_addr;
  }
}
```

Avec Caddy, les certificats arrivent tout seuls, aussi pour les domaines des utilisateurs. Gitness dit lesquels existent :

```text
{
  on_demand_tls {
    ask http://127.0.0.1:8080/v1/pages/ask
  }
}

https:// {
  tls {
    on_demand
  }
  reverse_proxy 127.0.0.1:8080
}
```

Avec le chart Helm, renseignez `pages.url`, et `pages.ingress` pour l'hôte wildcard.

### Sans wildcard {#one-host}

`GITNESS_PAGES_NAMESPACE_IN_PATH=true` met tous les sites sur un seul hôte : `https://pages.example.com/acme/shop/`. Un enregistrement DNS et un certificat suffisent.

Tous les sites partagent alors cet hôte, et les scripts de l'un pourraient lire les autres. C'est pourquoi **seuls ceux que tout le monde peut lire** sont servis de cette façon.

### Sur votre machine

Avec le fichier Docker Compose, écrivez `GITNESS_PAGES_URL=http://pages.localhost:8080` dans `.env` : les navigateurs résolvent `*.localhost` tout seuls.

## Limites

- 100 Mo pour un site, décompressé. `max_pages_size` le change, comme dans GitLab : pour l'instance, un groupe ou un projet, en Mo, et 0 pour aucune limite.
- 200 000 fichiers.
- Un site a besoin des artefacts de son job : ils doivent être là quand il est publié.

## En ligne de commande

```bash
gitness pages get                          # son adresse, et pourquoi le dernier job a échoué
gitness pages ls                           # les déploiements
gitness pages restore 42                   # revenir en arrière
gitness pages access --level public
gitness pages domain add --domain www.example.com
gitness pages domain verify www.example.com
gitness store create pages --region fr-par # un propriétaire : le bucket
```

[L'API](./rest-api.mdx) a les routes de GitLab, `/projects/:id/pages` et `/projects/:id/pages/domains`.

## Ce qui n'y est pas

- Les domaines uniques : un site a toujours l'adresse de son projet.
- Les certificats dans Gitness : ils sont dans le proxy.
- Les sites que GitLab a publiés avant [une migration](./migrate-from-gitlab.md) : relancez leur job.
