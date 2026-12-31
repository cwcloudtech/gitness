---
title: "Registre de conteneurs et registre de paquets"
sidebar_label: "Registres de conteneurs et de paquets"
description: "Poussez vers Gitness des images Docker, des charts Helm et des paquets npm, Maven, PyPI, NuGet, Composer ou Terraform, stockés dans un bucket ou chez votre fournisseur cloud."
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

Rien n'est gardé sur le disque de Gitness. Les paquets sont dans un bucket, et les images dans un bucket ou dans un registre de votre cloud. Gitness vérifie qui peut lire ou écrire, et leur parle avec une clé dont personne d'autre n'a besoin.

Il y a deux façons d'avoir cet endroit :

- **donner un bucket** à vous, quel que soit son fournisseur : il ne faut rien d'autre,
- le faire **créer** en deux clics, quand un administrateur a connecté un [fournisseur d'infrastructure](./infrastructure.md) dans *Administration > Infrastructure*. Le seul aujourd'hui est CWCloud.

## 1. Choisir où ils sont

Un propriétaire le fait une fois, dans *Paramètres > Paquets et registres* d'un projet ou d'un groupe. Un projet qui n'a pas les siens suit ceux de son groupe le plus proche : les régler dans le groupe principal suffit pour tous ses projets.

### Donner un bucket {#give-a-bucket}

C'est toujours possible, avec ou sans fournisseur d'infrastructure, pour les images comme pour les paquets. Les champs sont ceux des [dépôts scion](./scion.md#le-stockage-dans-un-bucket) :

| Champ | Ce que c'est |
|---|---|
| Adresse du stockage | Celle de son API S3, comme `https://s3.fr-par.scw.cloud`. Vide pour AWS |
| Région | Celle du bucket |
| Bucket | Son nom. Il doit exister |
| Dossier | Facultatif, quand le bucket contient autre chose |
| Clé d'accès, clé secrète | Elles doivent pouvoir y lire, écrire, lister et supprimer |

Gitness les essaie d'abord : rien n'est enregistré si elles ne marchent pas. La clé secrète est chiffrée, et n'est plus jamais montrée. Les images et les paquets peuvent partager un bucket, même avec les dépôts scion : chacun y a son dossier. Deux instances de Gitness n'en partagent jamais un, sauf avec deux dossiers.

### Le faire créer {#create}

Avec un fournisseur d'infrastructure, choisissez *En créer un nouveau*, puis le fournisseur et la région. Quand il n'y a qu'un seul choix, il est déjà fait. Rien d'autre n'est demandé.

- Le nom est celui du projet ou du groupe, et CWCloud ajoute quelques caractères qui le rendent unique. Gitness garde le vrai nom, et les paramètres le montrent.
- La création prend de quelques secondes à quelques minutes. Restez sur la page.
- Quand le fournisseur ne donne pas de clé, le formulaire demande deux champs : l'utilisateur et le mot de passe du registre, ou la clé d'accès et la clé secrète du bucket.
- **Renouveler les clés** fait créer une nouvelle clé par le fournisseur, et Gitness la garde. L'ancienne cesse aussitôt de fonctionner. *Remplacer les clés* prend une clé que vous tapez, après l'avoir essayée.
- Un administrateur de l'instance peut aussi [en importer un existant](./infrastructure.md#import).
- Un registre ou un bucket ne peut être retiré qu'une fois vide. Il reste chez le fournisseur : Gitness n'en supprime jamais.

### Les images dans un bucket {#in-a-bucket}

Certains clouds n'ont que des buckets. Quand vous faites créer le registre, Gitness essaie les deux, dans cet ordre :

1. Il demande un **registre de conteneurs** à CWCloud.
2. Quand CWCloud répond une 405, parce que ce cloud n'en a pas, il demande un **bucket** dans la même région.
3. Quand le bucket reçoit une 405 lui aussi, rien n'est créé, et la page demande de choisir un autre fournisseur.

Un bucket coûte souvent moins cher qu'un registre. Activez *Créer le registre dans un bucket* pour le demander tout de suite, sans la première étape. En ligne de commande, c'est `gitness store create registry --in-bucket`.

Dans ce bucket, comme dans celui que vous donnez, c'est Gitness le registre : il y garde les couches et les manifestes. `docker`, `podman`, `helm`, `cosign` et les autres ne voient aucune différence : l'adresse, les droits et les commandes sont les mêmes. Les paramètres disent que les images sont dans un bucket, et la clé est celle d'un bucket.

- Les couches passent par Gitness, dans les deux sens : les clients n'ont pas besoin d'accéder au bucket.
- Chaque image a son dossier, `images/<nom>-<id>/`. Deux images n'y partagent jamais un fichier. N'y changez rien à la main.
- C'est Gitness qui fait le ménage : quand un tag est supprimé, ses couches dont aucun autre tag n'a besoin partent en arrière-plan. Une couche envoyée dans les dernières 24 heures reste jusqu'au ménage suivant, car elle peut appartenir à un push qui n'est pas fini.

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
gitness store give registry --bucket images --endpoint https://s3.fr-par.scw.cloud --region fr-par \
  --access-key "$ACCESS_KEY" --secret-key "$SECRET_KEY"
gitness store refresh packages
gitness store group get registry --group acme
```

Une image supprimée disparaît aussitôt. Le registre du fournisseur la supprime en arrière-plan, et peut garder ses couches jusqu'à son propre nettoyage : cela dépend du fournisseur. Dans un bucket, [c'est Gitness qui le fait](#in-a-bucket).

Supprimer un projet supprime ses images et ses paquets.

## Ce qui n'y est pas

- Conan, Debian, RubyGems, Go et l'index Helm classique (`index.yaml`) : poussez les charts avec `oci://`.
- Les politiques de nettoyage, et les tags et paquets protégés.
- Le renvoi vers npmjs, PyPI ou Maven Central de ce qui n'est pas trouvé, et le proxy de dépendances. Configurez ces registres à côté de celui de Gitness, ou donnez-lui un scope comme `@acme`.
- Les images et les paquets que GitLab gardait sur son disque ou dans son stockage objet : après une [migration](./migrate-from-gitlab.md), les paquets sont listés mais ne se téléchargent pas, et les images ne sont pas listées. Poussez-les à nouveau.

Un fichier d'un paquet a 5 Go au plus, ce que change [`GITNESS_PACKAGE_MAX_MB`](./configuration.md).
