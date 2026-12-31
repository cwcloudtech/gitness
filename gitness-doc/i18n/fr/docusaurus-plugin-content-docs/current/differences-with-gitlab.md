---
title: "Gitness ou GitLab CE : les différences"
sidebar_label: "Différences avec GitLab"
description: "Ce que Gitness ne fait pas encore, ce qu'il fait autrement et ce qu'il ajoute à GitLab Community Edition : agents IA, projets scion, CI/CD et PostgreSQL."
tags:
  - gitness
  - GitLab
---

# Différences avec GitLab

Gitness connaît la base de données de GitLab Community Edition **19.x**. Ce qu'il ne fait pas encore reste dans la base et sur le disque : rien n'est supprimé.

## Pas disponible

| | |
|---|---|
| Paquets Conan, Debian, RubyGems et Go, politiques de nettoyage, proxy de dépendances | Les [autres paquets et les images](#registries) y sont |
| Domaines uniques et certificats de Pages | Les [sites eux-mêmes](./pages.md) marchent : les certificats sont dans votre proxy |
| Stockage objet pour le cache du runner | Il reste sur le runner |
| LDAP, clés WebAuthn | [Google, GitHub, Keycloak, n'importe quel serveur OpenID Connect, ou SAML](./sign-in.md) |
| Device flow, `client_credentials` et enregistrement automatique des applications OAuth | [Les applications elles-mêmes](./identity-provider.md) marchent |
| API GraphQL | |
| États Terraform, agents Kubernetes, feature flags, suivi d'erreurs | |
| Service desk, e-mails entrants | |
| Import de projets depuis GitHub, Bitbucket et d'autres | [GitLab et Gitness](./synchronize.md) se copient |
| Verrous de fichiers de Git LFS | LFS lui-même marche |
| Fonctions des éditions payantes (règles d'approbation, tableaux de bord de sécurité…) | |
| Duo et les autres fonctions d'IA | Gitness a [les siennes](#plus-que-gitlab-ce-pour-les-agents-ia) |

## Différent

- **Les e-mails** se configurent dans l'administration, pas dans un fichier : CWCloud, Brevo, SendGrid ou SMTP. Les réglages de `gitlab.rb` sont à retaper. Voir [E-mails](./emails.md). On ne peut pas répondre par e-mail, et il n'y a ni résumé d'un push ni signature S/MIME.
- **Langues** : l'interface est en anglais, français, espagnol, italien, allemand, arabe, mandarin et russe. Elle suit le navigateur tant que l'utilisateur n'en choisit pas une.
- **Thèmes** : les modes, les six thèmes et les sept colorations du code sont ceux de GitLab, et les utilisateurs gardent ceux qu'ils avaient. Le thème donne aussi sa couleur aux boutons, orange par défaut. Les utilisateurs ne règlent ni les couleurs des diffs ni la largeur des pages. Un administrateur choisit aussi le [thème par défaut, les logos et un CSS](./appearance.md) pour toute l'instance. De la page *Apparence* de GitLab, le titre, les logos et l'icône sont repris ; les textes de la page de connexion, les messages d'en-tête et de pied de page et les réglages PWA ne le sont pas.
- **Modifier un fichier** : *Modifier* ouvre Monaco, avec la coloration de l'extension du fichier. Le changement est commité directement, ou ouvre une merge request depuis une branche temporaire, supprimée une fois mergée. Le [Web IDE](./web-ide.md) est fait avec Monaco lui aussi, pas avec VS Code : il n'a pas d'extensions, mais il a [un terminal](#web-ide-terminal).
- **Les jetons d'accès** peuvent vivre sans date d'expiration.
- **Les tâches de fond** sont dans PostgreSQL. Il n'y a ni Redis, ni Sidekiq, ni Gitaly.
- **Stockage objet** : un [stockage S3](./configuration.md#stockage-objet) pour les fichiers envoyés, les objets LFS, les artefacts, les journaux et les sauvegardes. Les fichiers passent toujours par l'API, jamais par une adresse du bucket. Les dépôts git restent sur le disque, comme dans GitLab. Ceux de scion peuvent aller [dans un bucket](./scion.md#le-stockage-dans-un-bucket).
- **La configuration** est dans des variables d'environnement. Les réglages de `/etc/gitlab/gitlab.rb` ne sont pas lus, ceux de l'administration le sont.

## Les registres de conteneurs et de paquets {#registries}

Les [registres](./registry.md) ont les adresses, l'API et les pages de GitLab : `docker`, `helm`, `npm`, `mvn`, `twine` et les autres se configurent de la même façon. Ce qui change, c'est l'endroit où sont les fichiers.

| | GitLab | Gitness |
|---|---|---|
| Où sont les images | Un registre à installer à côté de GitLab, sur son disque ou dans un bucket | Un registre que le [fournisseur d'infrastructure](./infrastructure.md) crée chez votre cloud, ou un bucket : c'est [alors Gitness le registre](./registry.md#in-a-bucket) |
| Où sont les paquets | Sur le disque de GitLab, ou dans un bucket pour toute l'instance | Dans un bucket que le fournisseur crée, ou que vous donnez |
| Qui les active | L'administrateur, dans `gitlab.rb` | Un propriétaire, pour un projet ou pour un groupe et tous ses projets |
| Ce qui est demandé | Rien | Le **fournisseur**, puis la **région**. Le nom est celui du projet, avec un suffixe aléatoire |
| Les clés | Dans `gitlab.rb` | Dans la base, chiffrées, avec un bouton pour les faire renouveler |
| Sans fournisseur d'infrastructure | | Un propriétaire [donne un bucket](./registry.md#give-a-bucket) |
| Plusieurs projets, plusieurs régions | Un seul endroit pour tous | Chaque groupe ou projet peut avoir le sien |
| Charts Helm | Un index classique, ou OCI | OCI seulement : `helm push` vers `oci://` |
| Les sites de [Pages](./pages.md) | Sur le disque, ou dans un bucket pour toute l'instance, avec leur propre serveur à faire tourner | Dans un bucket, comme les paquets. L'API les sert : rien d'autre à faire tourner |
| Images, paquets et sites d'avant la migration | | À pousser à nouveau : les paquets sont listés, sans leurs fichiers. Pour les sites, relancez leur job |

## Plus que GitLab CE pour les agents IA

L'assistant de GitLab, ses agents et les skills qu'ils lisent demandent une édition payante (Premium ou Ultimate). La Community Edition a un serveur MCP, depuis la 19.2. Gitness a tout ceci sous licence MIT :

- un [assistant](./ai.md#lassistant) dans l'interface, avec le fournisseur de votre choix et votre propre abonnement, qui demande avant de modifier quoi que ce soit ;
- un [jeton](./ai.md#son-jeton) créé pour chaque question, avec au plus vos droits, révoqué avec la réponse ;
- un [serveur MCP](./ai.md#serveur-mcp) pour votre propre client IA, qui prend un jeton d'accès personnel ;
- des [skills](./skills.md) dans les dépôts, que tous les agents de code trouvent, et que les groupes donnent à leurs nouveaux projets ;
- un [agent et un serveur MCP en ligne de commande](./cli.md#ia).

## Plus que GitLab : les projets scion

GitLab n'a que des dépôts git. Gitness les a aussi, et ajoute un deuxième type de projet, **scion**, fait pour que beaucoup de personnes ou d'agents travaillent sur la même branche. C'est l'architecture qu'[Anthropic a décrite](https://www.anthropic.com/research/redesigning-source-control) pour ses propres agents, avec le protocole ouvert de [CarterT27/scion](https://github.com/CarterT27/scion).

| | GitLab | Gitness, projet scion |
|---|---|---|
| `main` a bougé depuis votre dernier fetch | Le push est refusé : fetch, rebase, puis nouveau push | Le serveur rebase le changement et le met sur la branche |
| 20 agents qui envoient 60 changements sur `main` en même temps, dans les sources de Linux | [77 à 83 s avec git, environ 380 push refusés](./scion.md#benchmark) | 3 à 3,4 s, aucun refus |
| Un changement corrigé | De nouveaux commits ou un push forcé | Une nouvelle révision du même changement |
| Merge requests, diffs, commentaires, pipelines | Oui | Les mêmes |
| `git clone`, `git fetch` | Oui | Oui, et `git push` aussi |
| Plusieurs serveurs | Un disque partagé, ou Gitaly avec ses propres disques | [Des instances stateless](./scion.md#passer-à-léchelle-sans-aucun-état), avec PostgreSQL et un bucket |
| Passer d'un type à l'autre | | Dans les paramètres, [dans les deux sens](./scion.md#convertir-un-projet-existant) |

Les chiffres avec git ont été mesurés sur un projet git de Gitness, pas sur un serveur GitLab. Les refus viennent de git lui-même : ils sont donc les mêmes sur n'importe quel serveur. [Le tutoriel](./scion.md) explique comment travailler avec.

## Plus que GitLab : les rapporteurs externes {#external-reporters}

GitLab ouvre l'inscription avec tous les droits, ou comme utilisateurs externes. Gitness ajoute le **rapporteur externe** : tout le monde peut s'inscrire, confirmer son adresse, puis ouvrir des tickets sur les projets publics, et rien d'autre. Un administrateur peut lui donner plus de droits ensuite. [Comment l'activer](./sign-in.md#sign-up).

## Les labels sont réservés aux developers

Dans GitLab, un planner ou un reporter peut poser un label. Dans Gitness, il faut être developer, car un label peut [lancer un agent](./ai.md#ai-auto-dev).

Dans la liste des labels d'un ticket, d'une merge request ou d'un epic, un developer peut aussi taper un nom qui n'existe pas et choisir **Créer le label**. Il reçoit une couleur aléatoire, modifiable dans *Gestion > Labels*.

## Plus que GitLab : exporter et importer les labels {#labels-files}

Dans *Gestion > Labels* d'un projet ou d'un groupe, *Exporter* donne un fichier JSON avec tous les labels, ceux des groupes au-dessus aussi. *Importer* les ajoute à un autre projet ou groupe :

- un label qui a le même nom prend la couleur, la description et la priorité du fichier, et les tickets le gardent,
- un label que le projet reçoit déjà de son groupe reste comme il est,
- un label incorrect est refusé avec la raison, et les autres sont importés.

Il faut être developer pour importer. Avec la [ligne de commande](./cli.md) :

```shell
gitness label export --project team/shop > labels.json
gitness label import labels.json --project team/other
```

## Plus que GitLab : exporter et importer les tableaux {#boards-files}

*Planification > Tableaux des tickets* a les deux mêmes boutons. Le fichier contient le nom de chaque tableau et de ses listes, pas les tickets :

- un tableau qui a le même nom prend les listes du fichier, dans leur ordre, et les autres tableaux restent comme ils sont,
- un label qui n'existe ni dans le projet ni dans ses groupes est créé, avec une couleur au hasard. Pour garder les couleurs, importez d'abord les labels,
- un tableau incorrect est refusé avec la raison, et les autres sont importés.

Il faut être developer pour importer. Avec la [ligne de commande](./cli.md) :

```shell
gitness board export --project team/shop > boards.json
gitness board import boards.json --project team/other
```

## Plus que GitLab : les GitOps bump rules

Quand une pipeline est toute verte, Gitness écrit la version du projet dans le dépôt de son déploiement. GitLab n'a pas de réglage pour ça : chaque projet a besoin d'un job, d'un script et d'une image avec git.

| | GitLab | Gitness |
|---|---|---|
| Tags d'images dans un fichier YAML | Un job et un script à écrire | Une [bump rule](./bump-rules.md) dans les paramètres, avec les tags en badges |
| Dossiers à copier, comme les migrations SQL | Dans le script | Dans la règle : une migration Flyway déjà présente n'est jamais réécrite |
| Un push au même moment, deux pipelines dans le désordre | Dans le script | Nouvel essai sur le nouveau commit, et la version ne recule jamais |
| Réutilisation dans un autre projet | Copier le job et son script | Export et import en JSON |
| Dépôts à bumper | Git | Git, sur n'importe quel serveur, ou [scion](./scion.md), sur [une ou plusieurs branches](./bump-rules.md#choose-the-branches-to-bump) |

[Le tutoriel](./bump-rules.md) l'explique pas à pas.

## Mirrors {#mirrors}

Les mirrors de GitLab (push) ne sont pas lus. Les [mirror rules](./mirror-rules.md) de Gitness les remplacent : elles attendent une pipeline verte quand le projet a une CI/CD, leurs identifiants sont dans une variable CI/CD, et la branche peut y avoir un autre nom. Elles marchent aussi avec [scion](./scion.md). Elles ne poussent que les branches protégées que vous choisissez, pas les tags.

## Plus que GitLab : un terminal dans le Web IDE {#web-ide-terminal}

Le Web IDE de GitLab n'a un terminal qu'une fois relié à un workspace ou à une machine que vous installez, donc à du compute à payer. Celui de Gitness a [un terminal](./web-ide.md#terminal) qui tourne dans le navigateur, sans rien à installer : `git`, `gitness`, `ls`, `cat`, `find`, `grep`, `sed`, `awk` et leurs tubes. [Python](./web-ide.md#python) y est aussi intégré, avec sa bibliothèque standard : un script lit et modifie les fichiers du projet. Le terminal travaille sur les fichiers ouverts et s'authentifie seul avec un jeton de 2 heures. Il ne compile pas votre projet.

En dehors du Web IDE, [Web cli](./cli.md#web-cli) dans la barre latérale ouvre le même terminal sur n'importe quelle page, déjà authentifié. Depuis la page d'un projet, il a ses fichiers et commite dessus. [Pourquoi il n'a pas de machine derrière lui](./web-ide.md#no-cloud-machine).

## Plus que GitLab CE : les epics {#more-than-gitlab-ce-the-epics}

GitLab réserve les epics et leur feuille de route à ses éditions payantes. Gitness a [les deux](./epics.md), sur les tables de GitLab et avec la même API : les epics d'un GitLab Premium ou Ultimate sont là après une migration. Dans Gitness, un epic se ferme avec tout ce qu'il contient depuis sa page. Les tableaux d'epics, les epics liés, l'état de santé et les commentaires des epics n'y sont pas.

## Plus que GitLab CE : les secrets dans Vault {#more-than-gitlab-ce-the-secrets-in-vault}

Une variable CI/CD peut être [un chemin dans HashiCorp Vault ou OpenBao](./vault.md), configuré une seule fois par un administrateur. GitLab réserve son intégration avec Vault, le mot-clé `secrets`, à ses versions payantes : Gitness ne lit pas ce mot-clé. Les administrateurs peuvent aussi [parcourir les secrets, les modifier](./vault.md#browse-and-change-the-secrets) et [en partager un une seule fois](./vault.md#share-a-one-time-secret).

## CI/CD

- `run` (steps) et `secrets` (coffres-forts) rendent la configuration invalide, comme un mot-clé inconnu.
- Un job `pages` s'exécute, mais rien ne publie son site.
- `include: component` trouve les composants de la même instance. Il n'y a pas de catalogue.
- Annuler un pipeline l'arrête tout de suite, même si un runner est lent ou perdu : ses jobs n'attendent pas leur `after_script`. Annuler un seul job lance encore son `after_script` ; l'annuler une seconde fois force l'arrêt.
- Il n'y a ni terminal web dans les jobs, ni merge trains.

## PostgreSQL

| Version | |
|---|---|
| 17 | Celle du fichier Compose |
| 13 à 16 | Marche |
| 12 et avant | Ne peut pas marcher : le schéma de GitLab demande la version 13 |
