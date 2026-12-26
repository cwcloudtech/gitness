---
title: "Tutoriel GitOps : les bump rules"
sidebar_label: "GitOps bump rules"
description: "Écrire la version d'un projet dans le dépôt de son déploiement quand sa pipeline est toute verte : tags d'images, dossiers, migrations SQL, en git ou scion."
tags:
  - gitness
  - GitOps
  - CI/CD
---

# GitOps bump rules

En GitOps, un dépôt décrit ce qui est déployé : un playbook Ansible, un chart Helm, une application ArgoCD. Quand une nouvelle version de votre application est construite, il faut l'y écrire. C'est souvent un job, avec un script et un fichier JSON dans chaque projet.

Une **bump rule** le fait sans job ni script. Quand une pipeline d'une branche ou d'un tag protégé est toute verte, Gitness prend la version du projet et la committe dans l'autre dépôt.

Dans cette page, le projet `team/shop` a sa version dans un fichier `VERSION`, et `infra/playbook` le déploie. Son fichier `env/prod.yml` contient les tags des images :

```yaml
shop_api_tag: "1.4.0"  # l'API
shop_ui_tag: "1.4.0"
```

## 1. Protéger la branche {#1-protect-the-branch}

Seule une branche **protégée** peut bumper. La branche par défaut est protégée dès le départ. Pour une autre : *Paramètres > Dépôt > Branches protégées*.

La branche doit être protégée quand la pipeline commence, et l'être encore quand elle finit.

Si vos versions sont des tags git, ce sont eux qu'il faut protéger, par exemple `v*` : *Paramètres > Dépôt > Tags protégés*. [Voir plus bas](#versions-from-the-tags).

## 2. Donner les identifiants {#2-give-the-credentials}

Dans `infra/playbook`, créez un jeton d'accès (*Paramètres > Jetons d'accès*) avec le rôle Maintainer et ces scopes :

| Le dépôt à bumper | Scopes |
|---|---|
| Git | `write_repository`, et `read_api` pour lister ses branches protégées dans le formulaire |
| Scion, sur Gitness | `api` |

Puis, dans `team/shop`, créez une variable CI/CD (*Paramètres > CI/CD > Variables*), par exemple `GIT_INFRA_CREDENTIALS`. Masquez-la et protégez-la. Une variable d'un groupe parent ou de l'instance marche aussi.

**Sa valeur doit être `USERNAME:PASSWORD`**, par exemple `bot:glpat-…`. Le mot de passe est le jeton. Gitness vérifie ce format quand vous enregistrez la règle et avant chaque bump. Un jeton seul est refusé.

## 3. Créer la règle {#3-create-the-rule}

Dans `team/shop` : *Paramètres > Dépôt > GitOps bump rules > Ajouter une règle de bump*.

| Champ | Exemple | |
|---|---|---|
| Nom | `production` | Unique dans le projet |
| Branche ou tag protégé | `main` | Ce sont ses pipelines qui bumpent. La liste contient les branches, puis les tags, chacun avec son badge |
| Protocole | `git` | `git` ou `scion`, celui de l'**autre** dépôt |
| Dépôt à bumper | `https://git.example.com/infra/playbook.git` | En HTTPS. `$$CREDS@` est ajouté si vous ne l'avez pas écrit |
| Variable qui remplace `$$CREDS` | `GIT_INFRA_CREDENTIALS` | |
| Branches à bumper | | Celle par défaut s'il n'y en a aucune. [Une ou plusieurs](#choose-the-branches-to-bump), parmi les branches protégées |
| Fichier YAML des tags | `env/prod.yml` | Il doit exister |
| Tags à bumper | `shop_api_tag`, `shop_ui_tag` | |
| Dossiers à écraser | | [Voir plus bas](#copy-folders-and-sql-migrations) |
| Fichier de version | `VERSION` | Sa première ligne est la version. Seulement pour une branche |
| Préfixe | | `ee-` écrit `ee-1.5.0` |

![Le formulaire de la bump rule production](/img/screenshots/fr/bump-rule.webp)

Un projet peut avoir plusieurs règles, pour la même branche ou pour d'autres : une pour la préproduction, une pour la production.

Dans le tableau et dans le formulaire, les tags et les branches à bumper sont des badges : la croix en supprime un, après confirmation, et **+** en ajoute d'autres.

![Les bump rules d'un projet, avec leur dernier bump](/img/screenshots/fr/bump-rules.webp)

## 4. Sortir une version {#4-release}

Écrivez `1.5.0` dans `VERSION`, committez et poussez sur `main`. Quand la pipeline est verte, `infra/playbook` reçoit un commit *Bump shop to 1.5.0*, avec le lien de la pipeline :

```yaml
shop_api_tag: "1.5.0"  # l'API
shop_ui_tag: "1.5.0"
```

Les commentaires et l'ordre du fichier restent. ArgoCD, Flux ou la pipeline de `infra/playbook` fait le reste.

## Des versions à partir des tags {#versions-from-the-tags}

Choisissez un tag protégé à la place d'une branche, par exemple `v*`, quand un projet sort ses versions avec des tags git. Il n'y a alors pas de fichier de version : **le nom du tag est la version**.

| Tag | Version |
|---|---|
| `1.5.0` | `1.5.0` |
| `v1.5.0` | `1.5.0`, sans son `v` |
| `v1.5.0-rc.1` | `1.5.0-rc.1` |
| `latest`, `v1.5`, `release-1.5.0` | Aucune : ces tags ne bumpent pas |

Les noms suivent [semver](https://semver.org/lang/fr/). Un tag bumpe quand il correspond à celui de la règle **et** qu'il est protégé.

Poussez `v1.5.0` : une fois sa pipeline verte, donc une fois ses images publiées, `infra/playbook` reçoit `1.5.0`. S'il a déjà une version plus récente, rien ne change : vous pouvez sortir `v1.4.1` après `v1.5.0`.

Une version comme `1.5.0-rc.1` bumpe aussi. Pour la garder hors de la production, donnez-lui un autre nom, comme `rc-1.5.0`, ou protégez et choisissez d'autres tags.

## Quand est-ce que ça bumpe ? {#when-does-it-bump}

Quand la pipeline de la branche ou du tag est **toute verte**. Il n'y a pas de bump quand :

- un job a échoué ou a été annulé, **même avec `allow_failure: true`** ;
- un job manuel qui bloque la pipeline attend encore ;
- c'est la pipeline d'une merge request, ou une pipeline enfant ;
- c'est la pipeline d'un tag qui n'est pas protégé, ou dont le nom n'est pas une version.

Le bump est une tâche de fond : ni la pipeline ni le push ne l'attendent. S'il échoue, il est retenté, trois fois en tout. Si quelqu'un pousse dans l'autre dépôt au même moment, le bump repart du nouveau commit : il ne force jamais un push.

Quand deux pipelines finissent dans le désordre, la plus ancienne ne ramène pas la version en arrière.

Les [messageries](./observability.md#discord-slack-and-other-chats) reçoivent un message quand un bump commence, et son résultat quand il finit, sauf si *Bump GitOps* est décoché dans leurs réglages. La colonne *Dernier bump* dit comment ça s'est passé :

| État | |
|---|---|
| En cours | La tâche travaille ou attend son prochain essai |
| Bumpé | L'autre dépôt a un nouveau commit |
| À jour | Il avait déjà cette version et ces fichiers, ou une version plus récente que le tag : pas de commit |
| Échoué | La raison est en dessous |

### Bumper à la main {#bump-by-hand}

Le bouton avec un triangle, à côté de *Modifier* et *Supprimer*, bumpe tout de suite depuis le **dernier commit** de la branche, ou depuis le tag de la **version la plus récente** : `v1.10.0` vient après `v1.9.0`. C'est utile pour une nouvelle règle, ou une fois réparé ce qui a échoué. Il marche aussi pour une règle désactivée.

Si sa dernière pipeline n'est pas toute verte, ou s'il n'y en a pas, Gitness vous demande d'abord de confirmer : il manque peut-être des images pour cette version.

Pour revenir à un tag plus ancien, nommez-le en ligne de commande : `gitness bump-rule run 4 --ref v1.4.0`.

## Choisir les branches à bumper {#choose-the-branches-to-bump}

Sans rien choisir, une règle bumpe la branche par défaut de l'autre dépôt. Avec **+**, à côté de *Celle par défaut*, choisissez une ou plusieurs branches, comme `staging` et `production` : elles sont bumpées **à la place de** celle par défaut. Pour la garder, ajoutez-la aussi.

- Chaque branche reçoit son propre commit, à partir de ses propres fichiers. Le fichier YAML doit exister dans chacune.
- Une branche qui échoue n'arrête pas les autres. *Dernier bump* indique alors *Échec*, avec le nom de chaque branche et la raison.
- Quand vous supprimez le dernier badge, la règle revient à la branche par défaut.

## Les tags {#the-tags}

Un tag est une clé du fichier YAML. Un point entre dans une clé : avec `image.tag`, c'est ce fichier qui change.

```yaml
image:
  repository: registry.example.com/shop
  tag: "1.5.0"
```

Une clé sans point qui n'existe pas est ajoutée à la fin du fichier.

Tous les tags de la règle reçoivent la version, même celui d'une image que cette pipeline n'a pas construite. Si votre pipeline ne construit que les images qui ont changé, vérifiez que les autres existent aussi avec cette version.

## Copier des dossiers et des migrations SQL {#copy-folders-and-sql-migrations}

Une règle peut aussi copier des dossiers du projet vers l'autre dépôt. Par exemple `shop-db/migrations` vers `roles/shop/files/migrations`, pour un playbook qui lance Flyway.

- Les fichiers du projet **remplacent** ceux de l'autre dépôt.
- **Rien n'y est supprimé**.
- Avec *Ajouter seulement les fichiers manquants*, ceux qui y sont déjà ne changent jamais.

Les migrations SQL demandent plus de soin : Flyway garde une somme de contrôle de celles qu'il a lancées, et refuse de démarrer quand l'une d'elles change. Gitness suit donc leurs noms, sans aucun réglage :

| Fichier | |
|---|---|
| `V12__add_orders.sql`, `U12__add_orders.sql` | Ajouté s'il manque. **Jamais réécrit** une fois présent |
| `R__views.sql` | Remplacé : Flyway le relance quand il change |
| Tout autre fichier | Remplacé |

Si l'autre dépôt a une autre migration avec la même version, comme `V12__other.sql`, Flyway refuserait les deux. Le bump échoue en nommant les deux fichiers, et rien n'est committé.

Avec un autre outil que Flyway (Alembic, Liquibase, des fichiers numérotés comme `001_init.sql`), cochez **Ajouter seulement les fichiers manquants**.

## Un dépôt scion {#a-scion-repository}

Choisissez le protocole **scion** quand le dépôt à bumper est un [projet scion](./scion.md). Le bump envoie un changeset et le fait atterrir sur la branche, même quand elle a bougé entre-temps. Pour un projet de Gitness, `git` marche aussi.

- Sur Gitness, l'adresse est celle du projet, comme `https://gitness.example.com/infra/playbook`, et le mot de passe est un jeton d'accès.
- Sur un autre serveur scion, l'adresse est celle du serveur, comme `https://scion.example.com`. La variable contient le nom et le secret d'un service. Ce serveur ne liste pas ses branches : tapez le nom, `main` par défaut.

Le protocole ne concerne que le dépôt à bumper. Votre propre projet peut être de n'importe quel type.

## Exporter et importer {#export-and-import}

*Exporter* donne un fichier JSON avec les règles cochées, ou toutes. *Importer* les ajoute à un projet, et une règle du même nom est remplacée. Celles qui sont fausses sont refusées avec la raison, et les autres sont importées.

```json
{
  "kind": "gitness_bump_rules",
  "bump_rules": [
    {
      "name": "production",
      "enabled": true,
      "branch": "main",
      "protected_tag": "",
      "version_file": "VERSION",
      "prefix": "",
      "protocol": "git",
      "git": "https://$$CREDS@git.example.com/infra/playbook.git",
      "variable": "GIT_INFRA_CREDENTIALS",
      "target_branches": [],
      "file": "env/prod.yml",
      "tags": ["shop_api_tag", "shop_ui_tag"],
      "folders": [
        {"source": "shop-db/migrations", "target": "roles/shop/files/migrations", "keep": false}
      ]
    }
  ]
}
```

Pour un tag, `branch` est vide et `protected_tag` contient son nom, par exemple `v*`.

`target_branches` est optionnel : s'il est absent ou vide, la règle bumpe la branche par défaut de l'autre dépôt, comme `main`. Un export plus ancien, avec `target_branch`, fonctionne toujours.

Le fichier contient le nom de la variable, jamais sa valeur. La branche ou le tag doit être protégé et la variable doit exister dans le projet qui l'importe.

## En ligne de commande {#on-the-command-line}

```shell
gitness bump-rule ls
gitness bump-rule create --name production --branch main \
  --git https://git.example.com/infra/playbook.git --variable GIT_INFRA_CREDENTIALS \
  --file env/prod.yml --tags shop_api_tag,shop_ui_tag
gitness bump-rule create --name cli --protected-tag 'v*' \
  --git https://git.example.com/infra/playbook.git --variable GIT_INFRA_CREDENTIALS \
  --file env/prod.yml --tags shop_cli_version
gitness bump-rule update 4 --target-branch staging,production
gitness bump-rule run 4          # tout de suite, depuis le dernier commit ou la dernière version des tags ; --force si la pipeline n'est pas verte
gitness bump-rule export > rules.json
gitness bump-rule import rules.json --project team/other
```

L'[API](./api.md) a les mêmes routes, sous `/v1/projects/:id/bump-rules`. Les mainteneurs du projet peuvent les utiliser, mais pas l'assistant IA.

## Quand ça échoue {#when-it-fails}

| Message | Que faire |
|---|---|
| La branche ou le tag n'est pas protégé | Protégez-le, puis lancez une nouvelle pipeline |
| Le tag n'est pas une version | Nommez-le comme `1.2.3` ou `v1.2.3` |
| La variable n'existe pas pour tous les environnements | Créez-la avec la portée *Tous* (`*`) |
| La variable doit être `USERNAME:PASSWORD` | Ajoutez le nom d'utilisateur devant le jeton, avec deux-points |
| Le dépôt refuse les identifiants | Vérifiez le jeton : sa date d'expiration et ses scopes |
| Le dépôt refuse le changement | Le jeton a besoin d'un rôle qui peut pousser sur cette branche, souvent Maintainer |
| Ce dépôt n'est pas un projet scion | Choisissez le protocole `git` |
| Ce dépôt est sur le réseau local | Un administrateur doit autoriser les requêtes vers le réseau local |
