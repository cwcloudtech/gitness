---
title: "Tutoriel : passer de gitlab.com à votre propre Gitness"
sidebar_label: "Passer de gitlab.com à Gitness"
description: "Quittez gitlab.com pour un Gitness hébergé chez vous : copiez les groupes, les projets et les variables CI/CD, et ré-appairez vos runners GitLab sans les réinstaller."
tags:
  - gitness
  - GitLab
  - CI/CD
---

# Passer de gitlab.com à votre propre Gitness

Vos projets sont sur gitlab.com, et vous les voulez sur un serveur à vous. Vous ne pouvez pas avoir la base de données de gitlab.com, donc pas la [reprendre](./migrate-from-gitlab.md) comme celle d'un GitLab à vous. Mais Gitness copie vos groupes par son API, et vos propres runners n'ont qu'à être ré-appairés : **rien à réinstaller**.

Dans cette page, le groupe `acme` passe de `https://gitlab.com` à `https://git.example.com`.

| | Ce qui se passe |
|---|---|
| Groupes, projets, tickets, merge requests, wikis, releases | [Copiés](#1-copy-your-groups) |
| `.gitlab-ci.yml` | Il marche tel quel, [avec quelques points à vérifier](#4-check-your-gitlab-ciyml) |
| Variables CI/CD | [Copiées avec un script](#2-copy-the-cicd-variables), ou recréées |
| Vos propres runners | [Ré-appairés](#3-pair-your-runners-again) |
| Les runners que gitlab.com vous prête | Ils restent là-bas : il vous faut au moins un runner à vous |
| Pipelines, paquets, images de conteneurs, webhooks, clés de déploiement | Ils restent sur gitlab.com |

Avant de commencer, [installez Gitness](./installation.md) et connectez-vous en tant qu'administrateur.

## 1. Copier vos groupes {#1-copy-your-groups}

Sur gitlab.com, créez un jeton d'accès personnel avec les portées `read_api` et `read_repository`.

Dans Gitness : *Administration > Synchronisation > Ajouter une instance*.

![gitlab.com comme instance à copier, avec le groupe acme](/img/screenshots/fr/gitlab-com-copy.webp)

**Indiquez votre groupe.** Sans lui, Gitness copie tout ce que le jeton voit.

Choisissez ensuite *Synchroniser*. Rien ne change sur gitlab.com, et votre équipe peut continuer d'y travailler : vous [récupérerez les derniers changements](#5-switch) à la fin.

Vous n'êtes pas administrateur de gitlab.com, donc son API ne donne pas les adresses e-mail. Les comptes de vos collègues attendent votre approbation dans *Administration > Utilisateurs*. Pour l'éviter, créez-les d'abord, avec le même nom d'utilisateur. [En savoir plus sur les comptes](./synchronize.md#les-comptes).

## 2. Copier les variables CI/CD {#2-copy-the-cicd-variables}

Elles ne sont pas dans la copie. S'il n'y en a que quelques-unes, recréez-les dans *Paramètres > CI/CD > Variables*, ou gardez les secrets [dans Vault](./vault.md).

Sinon, Gitness a la même API que GitLab, donc un script peut le faire. Il lui faut `jq`, `curl` 7.82 ou plus récent, et de chaque côté un jeton d'un mainteneur : `read_api` sur gitlab.com, `api` sur Gitness.

```shell
export GITLAB_TOKEN=glpat-... GITNESS_TOKEN=glpat-...

curl -sS --fail --header "PRIVATE-TOKEN: $GITLAB_TOKEN" \
    "https://gitlab.com/api/v4/projects/acme%2Fshop/variables?per_page=100" \
  | jq -c '.[] | select(.value != null) | {key, value, variable_type, protected, masked, raw, environment_scope, description}' \
  | while read -r variable; do
      curl -sS --fail-with-body --header "PRIVATE-TOKEN: $GITNESS_TOKEN" --json "$variable" \
        "https://git.example.com/api/v4/projects/acme%2Fshop/variables" > /dev/null \
        || echo "Non copiée : $(jq -r .key <<< "$variable")"
    done
```

Pour les variables d'un groupe, écrivez `groups/acme` à la place de `projects/acme%2Fshop`, dans les deux adresses.

:::note
Les variables *masquées et cachées* ne sortent jamais de gitlab.com : son API ne donne pas leur valeur. Recréez-les à la main.
:::

## 3. Ré-appairer vos runners {#3-pair-your-runners-again}

Un `gitlab-runner` officiel parle à Gitness comme à un GitLab. Vous gardez le programme, la machine et les réglages. Seuls l'adresse et le jeton changent : **le jeton de gitlab.com ne veut rien dire pour Gitness**, il vous en faut donc un nouveau.

### Créer le runner dans Gitness {#create-the-runner-in-gitness}

Au même endroit que sur gitlab.com : dans un projet ou un groupe (*Paramètres > CI/CD > Runners*), ou pour toute l'instance (*Administration > Runners*). Choisissez *Nouveau runner*, puis :

- donnez-lui **les mêmes tags** que sur gitlab.com, ceux de vos `.gitlab-ci.yml` ;
- cochez *Exécuter les jobs sans tag* si certains jobs n'en ont pas. Sur gitlab.com, les runners partagés s'en chargeaient.

Gitness affiche le jeton une seule fois :

![Le jeton du nouveau runner, et la commande qui l'enregistre](/img/screenshots/fr/gitlab-com-runner.webp)

### Quitter gitlab.com {#leave-gitlabcom}

Sur la machine du runner, ouvrez `/etc/gitlab-runner/config.toml` et changez **deux lignes**, `url` et `token` :

```toml
[[runners]]
  name = "build-1"
  url = "https://git.example.com"      # c'était https://gitlab.com
  token = "glrt-..."                   # celui de Gitness
  executor = "docker"
  [runners.docker]
    image = "alpine:latest"
    volumes = ["/cache"]
```

Tout le reste ne bouge pas : l'exécuteur, les volumes, `privileged`, le cache. Le runner relit le fichier de lui-même, en quelques secondes et sans redémarrage. Vérifiez-le :

```shell
sudo gitlab-runner verify
```

Il répond `is valid`. Le runner ne prend plus les jobs de gitlab.com. Supprimez-le aussi là-bas, dans *Settings > CI/CD > Runners*.

### Ou servir les deux pendant un temps {#or-serve-both-for-a-while}

Un runner peut travailler pour plusieurs serveurs. C'est utile quand vos projets déménagent les uns après les autres. Ajoutez Gitness à côté de gitlab.com :

```shell
sudo gitlab-runner register --non-interactive --url https://git.example.com --token glrt-... \
  --name gitness --executor docker --docker-image alpine:latest
```

Cela ajoute un second bloc `[[runners]]` au fichier, et le premier ne change pas. Ce bloc a les réglages par défaut : recopiez-y les vôtres, comme `privileged`, `volumes` ou le cache.

`concurrent`, en haut du fichier, est la limite des deux serveurs réunis.

Une fois que tout a déménagé, retirez le premier par son nom :

```shell
sudo gitlab-runner unregister --name build-1
```

### Avec Docker ou Kubernetes {#with-docker-or-kubernetes}

| Votre runner | Que faire |
|---|---|
| Dans un conteneur | Le fichier est dans le dossier monté sur `/etc/gitlab-runner`. Les commandes sont les mêmes, après `docker exec gitlab-runner` |
| Avec le chart Helm de GitLab | Changez `gitlabUrl` et `runnerToken` dans vos valeurs, puis `helm upgrade` |

Les jobs doivent aussi pouvoir joindre Gitness, pas seulement le runner : ils clonent depuis son adresse. Si son certificat vient de votre propre autorité, donnez-la au runner avec `tls-ca-file` dans le bloc.

Vous n'aviez pas de runner à vous ? Installez [celui de Gitness](./runners.md#le-démarrer), plus léger, ou `gitlab-runner`.

## 4. Vérifier votre .gitlab-ci.yml {#4-check-your-gitlab-ciyml}

La plupart des fichiers marchent sans aucun changement. Cherchez ceci :

| Dans votre fichier | Avec Gitness |
|---|---|
| `tags: [saas-linux-small-amd64]` et les autres `saas-…` | Ce sont les machines de gitlab.com. Retirez le tag, ou donnez-le à votre runner |
| `$CI_REGISTRY` | Elle marche telle quelle une fois qu'un propriétaire a [créé le registre](./registry.md) du projet ou de son groupe. Pour un autre, donnez son adresse dans [`GITNESS_REGISTRY`](./configuration.md) |
| `registry.gitlab.com/acme/…` | Ces images restent sur gitlab.com. Poussez-les vers votre nouveau registre avant de fermer le groupe |
| Un job `pages` | Il marche tel quel une fois qu'un propriétaire a [choisi un bucket](./pages.md#bucket). L'adresse du site change |
| `include: component: gitlab.com/…` | Les composants viennent de la même instance : copiez aussi leur projet, et écrivez `$CI_SERVER_FQDN` à la place de `gitlab.com` |
| `include: project`, `trigger: project` | Ces projets doivent avoir déménagé aussi |
| Des adresses écrites `https://gitlab.com/…` | Préférez `$CI_SERVER_URL` et `$CI_PROJECT_URL` |

`include: template` marche : Gitness a les modèles de GitLab. Le reste est dans [les différences avec GitLab](./differences-with-gitlab.md).

Lancez ensuite un pipeline à la main sur un projet (*Compilation > Pipelines*). La copie n'en démarre aucun.

## 5. Basculer {#5-switch}

1. Demandez à votre équipe de ne plus pousser sur gitlab.com.
2. *Administration > Synchronisation > Synchroniser à nouveau* : seuls les changements depuis la première copie sont récupérés.
3. Sur gitlab.com, archivez les projets : ils y restent, en lecture seule.
4. Chacun ajoute sa clé SSH à Gitness, puis change l'adresse de ses clones :

```shell
git remote set-url origin git@git.example.com:acme/shop.git
```

Pour garder une copie publique sur gitlab.com, n'archivez pas le projet : une [mirror rule](./mirror-rules.md) y pousse votre branche quand son pipeline est vert.

## En cas d'échec {#when-it-fails}

| Ce que vous voyez | Que faire |
|---|---|
| `verify` répond `is not valid` | Ce jeton n'est pas de ce serveur. Vérifiez que `url` et `token` ont changé tous les deux, et recopiez le jeton |
| Le runner est *Jamais contacté* | La machine ne joint pas Gitness, ou le programme ne tourne pas : `gitlab-runner status`, puis son log |
| Les jobs restent en attente | Aucun runner n'a leurs tags. Donnez-les à votre runner, ou cochez *Exécuter les jobs sans tag* |
| Le job démarre, mais ne peut pas cloner | Son conteneur ne joint pas l'adresse de Gitness, ou ne connaît pas son certificat |
| `x509: certificate signed by unknown authority` | Donnez `tls-ca-file` dans le bloc du runner |
| `not configured/enabled` à propos d'un job router, dans le log | Rien : [les jobs tournent](./runners.md#garder-vos-runners-gitlab) |
