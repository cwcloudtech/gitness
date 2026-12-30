---
title: "Registre de conteneurs et registre de paquets"
sidebar_label: "Registres de conteneurs et de paquets"
description: "Poussez vers Gitness des images Docker, des charts Helm et des paquets npm, Maven, PyPI, NuGet, Composer ou Terraform, stockés chez votre fournisseur cloud."
tags:
  - gitness
  - Docker
  - Helm
  - paquets
---

# Registre de conteneurs et registre de paquets

Gitness a les deux registres de GitLab, aux mêmes adresses et avec la même API :

- le **registre de conteneurs** a les images Docker, les charts Helm et les autres artefacts OCI,
- le **registre de paquets** a les paquets npm, Maven, Gradle, PyPI, NuGet et Composer, les modules Terraform, et n'importe quel autre fichier.

Rien n'est gardé sur le disque de Gitness. Les images sont dans un registre, et les paquets dans un bucket, qu'un **fournisseur d'infrastructure** crée chez votre cloud. Gitness vérifie qui peut lire ou écrire, et leur parle avec une clé dont personne d'autre n'a besoin.

:::info
Sans fournisseur d'infrastructure, rien de tout cela n'existe : ni les menus ni les routes. Un administrateur [en connecte un](./scion.md#faire-créer-le-bucket) dans *Administration > Infrastructure*. Le seul aujourd'hui est CWCloud.
:::

## 1. Les créer

Un propriétaire le fait une fois, dans *Paramètres > Paquets et registres* d'un projet ou d'un groupe. Un projet qui n'a pas les siens suit ceux de son groupe le plus proche : les créer dans le groupe principal suffit pour tous ses projets.

Choisissez le fournisseur, puis la région. Quand il n'y a qu'un seul choix, il est déjà fait. Rien d'autre n'est demandé.

- Le nom est celui du projet ou du groupe, et CWCloud ajoute quelques caractères qui le rendent unique. Gitness garde le vrai nom, et les paramètres le montrent.
- La création prend de quelques secondes à quelques minutes. Restez sur la page.
- Quand le fournisseur ne donne pas de clé, le formulaire demande deux champs : l'utilisateur et le mot de passe du registre, ou la clé d'accès et la clé secrète du bucket.
- **Renouveler les clés** fait créer une nouvelle clé par le fournisseur, et Gitness la garde. L'ancienne cesse aussitôt de fonctionner. *Remplacer les clés* prend une clé que vous tapez, après l'avoir essayée.
- Un registre ou un bucket ne peut être retiré qu'une fois vide. Il reste chez le fournisseur : Gitness n'en supprime jamais.

Tous les clouds de CWCloud ne sont pas proposés. La clé d'un registre d'AWS ou d'Alibaba n'est pas un mot de passe que docker accepte, et d'autres n'ont pas de registre, ou CWCloud ne sait pas encore l'y créer (OVH). Avec l'API, un tel cloud reçoit une 405 tout de suite, et rien n'est créé. Le bucket des paquets a plus de choix.

Quand vous les créez pour un groupe après qu'un projet a poussé quelque chose, rien ne bouge : ce qui est déjà là reste à sa place, et continue de fonctionner.

## 2. Se connecter

| Qui | Utilisateur | Mot de passe |
|---|---|---|
| Une personne | son nom d'utilisateur | un jeton d'accès : `read_registry` ou `write_registry` pour les images, `read_api` ou `api` pour les paquets |
| Un job | `$CI_REGISTRY_USER` ou `gitlab-ci-token` | `$CI_REGISTRY_PASSWORD` ou `$CI_JOB_TOKEN` |
| Un serveur | le nom d'utilisateur d'un jeton de déploiement | le jeton de déploiement : `read_registry`, `write_registry`, `read_package_registry` ou `write_package_registry` |

Les droits sont ceux du dépôt : qui peut lire le code peut récupérer, et un développeur peut pousser. Tout le monde peut récupérer depuis un projet public. Un job ne publie que dans son propre projet. Un mainteneur supprime les paquets, un développeur les images.

## 3. Les images et les charts {#container-registry}

L'adresse est celle de Gitness, suivie du chemin du projet, en minuscules. Un projet peut avoir plusieurs images : ajoutez leur nom après son chemin.

```shell
docker login git.example.com
docker build -t git.example.com/acme/shop/api:1.0 .
docker push git.example.com/acme/shop/api:1.0
```

Un chart Helm va dans le même registre :

```shell
helm registry login git.example.com
helm push shop-1.0.0.tgz oci://git.example.com/acme/shop/charts
helm install shop oci://git.example.com/acme/shop/charts/shop --version 1.0.0
```

Dans un job, il n'y a rien à configurer :

```yaml
build:
  image: docker:29
  services: [docker:29-dind]
  script:
    - echo "$CI_REGISTRY_PASSWORD" | docker login "$CI_REGISTRY" -u "$CI_REGISTRY_USER" --password-stdin
    - docker build -t "$CI_REGISTRY_IMAGE:$CI_COMMIT_SHORT_SHA" .
    - docker push "$CI_REGISTRY_IMAGE:$CI_COMMIT_SHORT_SHA"
```

Un job peut aussi avoir comme `image:` une image d'un projet privé : le runner reçoit de quoi la récupérer. Pour que Kubernetes puisse le faire, donnez-lui un jeton de déploiement avec `read_registry`.

`GITNESS_REGISTRY` l'emporte toujours quand elle est donnée : les jobs reçoivent alors l'adresse de cet autre registre.

:::note
docker ne parle qu'en HTTPS, sauf avec `localhost`. Si un proxy à vous est devant Gitness, il doit transmettre `/v2/` et `/jwt/auth`, sans limite sur la taille des requêtes.
:::

## 4. Les paquets {#packages}

Dans ces exemples, `42` est le numéro du projet, que sa page montre, et `$TOKEN` un jeton d'accès. Dans un job, utilisez `$CI_JOB_TOKEN`, `$CI_PROJECT_ID` et `$CI_API_V4_URL`.

### N'importe quel fichier

```shell
curl --header "PRIVATE-TOKEN: $TOKEN" --upload-file app.zip \
  "https://git.example.com/api/v4/projects/42/packages/generic/app/1.0.0/app.zip"
curl --header "PRIVATE-TOKEN: $TOKEN" -O \
  "https://git.example.com/api/v4/projects/42/packages/generic/app/1.0.0/app.zip"
```

### npm

```ini title=".npmrc"
@acme:registry=https://git.example.com/api/v4/projects/42/packages/npm/
//git.example.com/api/v4/projects/42/packages/npm/:_authToken=${TOKEN}
```

Puis `npm publish` et `npm install @acme/ui`. Pour installer depuis tous les projets d'un groupe, utilisez `/api/v4/groups/<groupe>/-/packages/npm/`. Les tags et `npm deprecate` marchent.

### Maven et Gradle

```xml title="pom.xml"
<distributionManagement>
  <repository>
    <id>gitness</id>
    <url>https://git.example.com/api/v4/projects/42/packages/maven</url>
  </repository>
</distributionManagement>
```

```xml title="settings.xml"
<server>
  <id>gitness</id>
  <username>ada</username>
  <password>glpat-…</password>
</server>
```

Dans un job, un en-tête `Job-Token` dans les `httpHeaders` du serveur marche aussi, comme avec GitLab. Les adresses pour installer sont celle du projet, `/api/v4/groups/<groupe>/-/packages/maven` et `/api/v4/packages/maven`.

### PyPI

```shell
twine upload --repository-url https://git.example.com/api/v4/projects/42/packages/pypi -u ada -p "$TOKEN" dist/*
pip install shop --index-url "https://ada:$TOKEN@git.example.com/api/v4/projects/42/packages/pypi/simple"
```

Un fichier ne peut pas être envoyé deux fois : changez la version.

### NuGet

```shell
dotnet nuget add source https://git.example.com/api/v4/projects/42/packages/nuget/index.json \
  --name gitness --username ada --password "$TOKEN" --store-password-in-clear-text
dotnet nuget push Acme.Tools.1.0.0.nupkg --source gitness
```

### Composer

Le paquet est un tag ou une branche du projet, qui a un `composer.json` :

```shell
curl --header "PRIVATE-TOKEN: $TOKEN" --data tag=v1.0.0 \
  "https://git.example.com/api/v4/projects/42/packages/composer"
```

```shell
composer config repositories.gitness composer https://git.example.com/api/v4/group/<groupe>/-/packages/composer/packages.json
composer config --auth http-basic.git.example.com ada "$TOKEN"
composer require acme/shop
```

### Terraform et OpenTofu

```shell
tar -czf net.tgz -C net .
curl --header "PRIVATE-TOKEN: $TOKEN" --upload-file net.tgz \
  "https://git.example.com/api/v4/projects/42/packages/terraform/modules/net/aws/1.0.0/file"
```

```hcl
module "net" {
  source  = "git.example.com/acme/net/aws"
  version = "1.0.0"
}
```

Le premier mot après l'hôte est le groupe. Le jeton va dans `~/.terraformrc`, ou dans la variable `TF_TOKEN_git_example_com`.

## Les voir, et les supprimer

*Déploiement > Registre de conteneurs* et *Déploiement > Registre de paquets* les listent, dans un projet et dans un groupe, avec leur taille, leur date et les commandes pour les installer.

La [ligne de commande](./cli.md) le fait aussi :

```shell
gitness registry ls
gitness registry tags 12
gitness registry delete-tag 12 1.0
gitness package ls --type npm
gitness store create registry --cloud scaleway --region fr-par   # un propriétaire
gitness store refresh packages
gitness store group get registry --group acme
```

Une image supprimée disparaît aussitôt. Le registre du fournisseur la supprime en arrière-plan, et peut garder ses couches jusqu'à son propre nettoyage : cela dépend du fournisseur.

Supprimer un projet supprime ses images et ses paquets.

## Ce qui n'y est pas

- Conan, Debian, RubyGems, Go et l'index Helm classique (`index.yaml`) : poussez les charts avec `oci://`.
- Les politiques de nettoyage, et les tags et paquets protégés.
- Le renvoi vers npmjs, PyPI ou Maven Central de ce qui n'est pas trouvé, et le proxy de dépendances. Configurez ces registres à côté de celui de Gitness, ou donnez-lui un scope comme `@acme`.
- Les images et les paquets que GitLab gardait sur son disque ou dans son stockage objet : après une [migration](./migrate-from-gitlab.md), les paquets sont listés mais ne se téléchargent pas, et les images ne sont pas listées. Poussez-les à nouveau.

Un fichier d'un paquet a 5 Go au plus, ce que change [`GITNESS_PACKAGE_MAX_MB`](./configuration.md).
