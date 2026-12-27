---
title: "Importer et synchroniser un autre GitLab"
sidebar_label: "Copier d'autres instances"
description: "Copiez les groupes, projets, tickets et utilisateurs d'un autre GitLab ou Gitness par son API, puis récupérez ses changements et résolvez les conflits."
tags:
  - gitness
  - GitLab
---

# Copier d'autres instances

Un administrateur peut copier les groupes, les projets et les tickets d'un autre GitLab, ou d'un autre Gitness, puis récupérer ses changements quand il le veut. L'autre instance doit seulement répondre à son API : rien n'y est installé, et rien n'y est modifié.

Pour remplacer un GitLab dont vous avez la base de données et les fichiers, [migrez-le](./migrate-from-gitlab.md) plutôt : les mots de passe, les jetons et les pipelines sont alors conservés aussi. Pour quitter gitlab.com, avec vos variables et vos runners, suivez [ce tutoriel](./move-from-gitlab-com.md).

## Ajouter une instance

Dans *Administration > Synchronisation > Ajouter une instance*, donnez :

| Champ | |
|---|---|
| Adresse | Celle de l'autre instance, comme `https://gitlab.example.com` |
| Jeton d'accès | Un jeton d'accès personnel avec les portées `read_api` et `read_repository`. Il est chiffré dans la base de données, et n'est plus jamais affiché |
| Groupe | Optionnel : seulement ce groupe, avec ses sous-groupes. Sans lui, tout ce que le jeton voit |
| Nom | Optionnel : l'adresse par défaut |

Choisissez ensuite *Synchroniser*. La copie se fait en arrière-plan, avec une barre de progression par type d'élément, et vous pouvez quitter la page. Une copie arrêtée, ou coupée par un redémarrage, reprend où elle en était.

Vous pouvez ajouter autant d'instances que vous voulez. Une adresse du réseau local est refusée, sauf si `GITNESS_ALLOW_LOCAL_WEBHOOKS` vaut `true`.

Ou avec la [ligne de commande](./cli.md) :

```shell
gitness admin remote create --url https://gitlab.example.com --token "$TOKEN" --group acme
gitness admin remote import 1
gitness admin remote get 1
gitness admin remote conflicts 1
```

## Ce qui est copié

- les groupes, avec leurs membres, labels, jalons et tableaux ;
- les projets, avec leurs réglages, membres, sujets, branches et tags protégés, forks, dépôt, wiki et fichiers LFS ;
- les tickets, les merge requests et leurs versions, avec leurs labels, personnes assignées, commentaires, fils et fichiers ;
- les releases.

Ils gardent leurs chemins, leurs numéros, leurs auteurs et leurs dates. Personne ne reçoit d'e-mail, de tâche ni de webhook pour ce qui est copié, et aucun pipeline ne démarre.

Ne sont pas copiés : les variables CI/CD, les pipelines, les runners, les webhooks, les clés de déploiement, les paquets, les extraits de code, les avatars, les réactions, le temps passé, les liens entre tickets, les epics, les approbations et les groupes invités dans un projet.

## Les comptes

Une personne qui a déjà un compte ici le garde tel quel. Il est retrouvé par son adresse e-mail, puis par son nom d'utilisateur. Pour les autres, cela dépend du jeton :

| Jeton | Nouveaux comptes |
|---|---|
| D'un administrateur | Tous les comptes, avec leur adresse. Chaque personne reçoit un lien pour choisir un mot de passe, si les [e-mails](./emails.md) sont configurés et si *Envoyer aux nouveaux comptes un lien pour choisir leur mot de passe* est coché |
| De quelqu'un d'autre | L'API ne donne pas les adresses : elles viennent des commits. N'importe qui peut écrire n'importe quelle adresse dans un commit, donc ces comptes attendent qu'un administrateur les approuve, dans *Administration > Utilisateurs*. La personne reçoit alors le lien |

Personne ne devient administrateur par une copie.

:::warning
Deux personnes qui ont le même nom d'utilisateur sur les deux instances sont prises pour une seule, qui reçoit les rôles des deux. Vérifiez les noms avant de copier une instance dont vous ne connaissez pas les utilisateurs.
:::

## Récupérer les changements

*Synchroniser à nouveau* ne lit que ce qui a changé depuis la dernière fois. Les deux côtés peuvent avoir bougé :

| | Résultat |
|---|---|
| Une branche ou un tag changé seulement là-bas | Mis à jour ici |
| Une branche ou un tag changé seulement ici | Il reste |
| Une branche ou un tag changé des deux côtés | C'est un conflit, et rien ne bouge tant que vous n'avez pas choisi |
| Un ticket ou une merge request changé des deux côtés | Le dernier changement l'emporte, et l'import dit lesquels |
| De nouveaux commentaires | Ils sont ajoutés |
| Supprimé là-bas | Il reste ici |
| Une branche supprimée ici | Elle reste supprimée |

Un ticket ou une merge request créé ici avec le numéro d'un autre là-bas n'est jamais remplacé : l'import le signale.

## Résoudre les conflits

Chaque conflit montre le dernier commit des deux côtés, combien de commits chacun a en propre, et lequel est le plus récent. Il y a trois façons d'en sortir :

- **Ouvrir une merge request** : l'autre version arrive dans une branche `sync/<instance>/<branche>`, avec une merge request vers la vôtre. Vous y résolvez les conflits comme pour n'importe quelle autre. C'est la seule façon de garder le travail des deux côtés.
- **Prendre la version de l'autre instance** : la vôtre quitte la branche. Son dernier commit reste dans le dépôt, et se retrouve donc par son SHA.
- **Garder la version d'ici** : la question vous sera reposée si la branche change là-bas.

Un tag, ou une branche du wiki, n'a que les deux dernières.
