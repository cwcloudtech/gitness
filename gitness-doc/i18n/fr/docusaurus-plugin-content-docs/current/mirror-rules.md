---
title: "Tutoriel : le mirror d'un dépôt"
sidebar_label: "Mirror rules"
description: "Pousser une branche protégée d'un projet vers GitHub, GitLab, Bitbucket ou un autre Gitness quand sa pipeline est toute verte, ou à chaque push sans CI/CD, en git ou scion."
tags:
  - gitness
  - git
  - CI/CD
---

# Mirror rules

Vous travaillez sur Gitness, et vous voulez le même code sur GitHub, GitLab, Bitbucket ou un autre Gitness. C'est souvent un job, avec un script qui lance `git push -f` sur chaque remote, et un runner qui a les clés.

Une **mirror rule** le fait sans job ni script. Quand une pipeline d'une branche protégée est toute verte, Gitness pousse son commit vers l'autre dépôt. Un projet sans CI/CD est copié à chaque push.

Dans cette page, la branche `main` du projet `team/shop` est copiée vers `https://github.com/example/shop.git`.

## 1. Donner les identifiants {#1-give-the-credentials}

Sur l'autre serveur, créez un jeton d'accès qui peut pousser vers le dépôt :

| L'autre dépôt | Jeton |
|---|---|
| GitHub | Un jeton *fine-grained* avec *Contents: read and write*, et *Workflows* si le dépôt a des GitHub Actions |
| GitLab, Gitness | `write_repository`, avec un rôle qui peut pousser sur la branche. Ajoutez `read_api` pour lister ses branches dans l'interface |
| Projet scion de Gitness | `api` |

Puis, dans `team/shop`, créez une variable CI/CD (*Paramètres > CI/CD > Variables*), par exemple `MIRROR_CREDENTIALS`. Masquez-la et protégez-la. Une variable d'un groupe parent ou de l'instance marche aussi : une seule suffit pour tous les projets.

**Sa valeur doit être `USERNAME:PASSWORD`**. Le mot de passe est le jeton. Un jeton seul est refusé.

## 2. Créer la règle {#2-create-the-rule}

Dans `team/shop` : *Paramètres > Dépôt > Mirror rules > Ajouter une règle de mirror*.

| Champ | Exemple | |
|---|---|---|
| Branche protégée | `main` | La branche à copier. Seules les [branches protégées](./bump-rules.md#1-protect-the-branch) sont dans la liste. Par défaut, celle du projet |
| Protocole | `git` | `git` ou `scion`, celui de l'**autre** dépôt |
| Dépôt cible | `https://github.com/example/shop.git` | En HTTPS. `$$CREDS@` est ajouté si vous ne l'avez pas écrit |
| Variable qui remplace `$$CREDS` | `MIRROR_CREDENTIALS` | |
| Branches cibles | | Optionnel. Sans aucune, la branche du même nom |
| Activé | | |

![Le formulaire d'une règle de mirror vers GitHub](/img/screenshots/fr/mirror-rule.webp)

Un projet peut avoir plusieurs règles, par exemple une par dépôt. Dans le tableau et dans le formulaire, les branches cibles sont des badges : la croix en supprime une, après confirmation, et **+** en ajoute d'autres. Une branche qui n'existe pas encore est créée.

:::warning
Le push est **forcé** : la branche cible devient identique à la vôtre, et les commits qui n'étaient que là-bas sont perdus. N'y travaillez pas.
:::

## Quand le mirror part-il ? {#when-does-it-mirror}

Quand la pipeline de la branche est **toute verte**, comme pour les [bump rules](./bump-rules.md#when-does-it-bump). Il n'y a pas de mirror quand un job a échoué ou a été annulé, même avec `allow_failure: true`, ni pour les pipelines des merge requests et des tags.

Un projet **sans CI/CD** n'a rien à attendre : chaque push sur la branche est copié tout de suite. C'est un projet qui n'a pas de fichier de configuration, et dans lequel Auto DevOps ne trouve rien à faire, ou dont les pipelines sont désactivées dans ses paramètres.

Un projet qui a une CI/CD attend toujours une pipeline verte. Un push qui n'en lance aucune, à cause de `[ci skip]` ou des règles de ses jobs, part avec la prochaine verte.

- Le commit de la pipeline, ou du push, est poussé, avec son historique. Les tags, les autres branches et les fichiers de Git LFS ne le sont pas.
- C'est une tâche de fond : ni la pipeline ni le push ne l'attendent. En cas d'échec, elle est retentée, trois fois en tout, sauf si un nouvel essai dirait la même chose.
- Quand deux pipelines finissent dans le désordre, la plus ancienne ne fait pas reculer la branche. Un push plus ancien non plus.
- Avec plusieurs branches, celle qui échoue n'arrête pas les autres.

La colonne *Dernier mirror* dit comment ça s'est passé : *En cours*, *Poussé*, *À jour* quand les branches avaient déjà ce commit, ou *Échoué* avec la raison.

![Les règles de mirror d'un projet, avec leur dernier mirror](/img/screenshots/fr/mirror-rules.webp)

### Lancer un mirror à la main {#mirror-by-hand}

Le bouton avec un triangle pousse tout de suite le **dernier commit** de la branche. C'est utile pour une nouvelle règle, ou une fois que vous avez réparé ce qui a échoué. Il marche aussi pour une règle désactivée.

Si sa dernière pipeline n'est pas toute verte, ou s'il n'y en a pas, Gitness vous demande d'abord de confirmer.

## Recevoir une notification {#get-a-notice}

Les [messageries](./observability.md#discord-slack-and-other-chats) (Discord, Slack, Teams…) reçoivent un message quand un mirror commence, et un autre quand il finit, avec son résultat : `success`, `unchanged`, ou `failed` et la raison. Ce sont celles du projet, sinon celles de l'instance.

Pour les arrêter, décochez *Mirror* dans les réglages de la messagerie : *Administration > Intégrations* pour l'instance, *Paramètres > Intégrations* pour un projet. Les bumps ont leur propre case, *Bump GitOps*.

## Un dépôt scion {#a-scion-repository}

Votre projet peut être de n'importe quel type, git ou [scion](./scion.md) : le mirror se fait de la même façon.

Choisissez le protocole **scion** quand l'autre dépôt est un projet scion d'un Gitness. Son adresse est celle du projet, par exemple `https://gitness.example.com/team/shop`. Chaque commit y devient le même changeset, avec tout l'historique. Les serveurs scion qui ne sont pas Gitness ne peuvent pas être la cible d'un mirror.

## Remplacer un job de mirror {#replace-a-mirror-job}

1. Créez la variable et la règle, puis lancez un premier mirror à la main.
2. Regardez la branche sur l'autre serveur.
3. Supprimez le job de `.gitlab-ci.yml`, avec son script et son runner.

Un job copie chaque push, même quand les tests échouent. La règle attend une pipeline verte. Si ce job était le seul, supprimez tout le fichier : sans CI/CD, chaque push est copié.

## Export et import {#export-and-import}

*Exporter* donne un fichier JSON avec les règles cochées, ou toutes. *Importer* les ajoute à un projet, et une règle pour la même branche et le même dépôt est remplacée.

```json
{
  "kind": "gitness_mirror_rules",
  "mirror_rules": [
    {
      "enabled": true,
      "branch": "main",
      "protocol": "git",
      "git": "https://$$CREDS@github.com/example/shop.git",
      "variable": "MIRROR_CREDENTIALS",
      "target_branches": []
    }
  ]
}
```

`enabled`, `branch`, `protocol` et `target_branches` sont optionnels. Sans `branch`, c'est la branche par défaut du projet. Le fichier contient le nom de la variable, jamais sa valeur.

## En ligne de commande {#on-the-command-line}

```shell
gitness mirror-rule ls
gitness mirror-rule create --branch main --git https://github.com/example/shop.git --variable MIRROR_CREDENTIALS
gitness mirror-rule update 4 --target-branch main,stable
gitness mirror-rule run 4        # tout de suite ; --force si la pipeline n'est pas verte
gitness mirror-rule export > mirrors.json
gitness mirror-rule import mirrors.json --project team/other
```

L'[API](./api.md) a les mêmes routes, sous `/v1/projects/:id/mirror-rules`. Les mainteneurs du projet peuvent les utiliser, mais pas l'assistant IA.

## En cas d'échec {#when-it-fails}

| Message | Que faire |
|---|---|
| The branch isn't protected | La protéger dans *Paramètres > Dépôt* |
| The variable doesn't exist for all the environments | La créer avec la portée *Tous* (`*`) |
| The variable must be `USERNAME:PASSWORD` | Ajouter le nom d'utilisateur avant le jeton, avec deux-points |
| The repository refuses the credentials | Vérifier le jeton : sa date d'expiration et ses scopes |
| The repository refuses the push | La branche est protégée là-bas. Y autoriser le push forcé, ou retirer la protection |
| This repository isn't a scion project | Choisir le protocole `git` |
| This repository is on the local network | Un administrateur doit autoriser les requêtes vers le réseau local |
