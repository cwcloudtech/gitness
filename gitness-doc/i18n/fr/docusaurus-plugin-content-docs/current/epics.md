---
title: "Epics et feuille de route : planifier à plusieurs"
sidebar_label: "Epics et feuille de route"
description: "Réunir les tickets de plusieurs projets dans des epics, les suivre sur un Gantt simplifié et fermer un epic avec tout son contenu, dans Gitness, gratuitement."
tags:
  - gitness
  - epics
---

# Epics et feuille de route

Un **epic** est un objectif qui demande plusieurs tickets, souvent dans plusieurs projets. Il appartient à un groupe, et peut contenir d'autres epics. Ils sont dans le menu *Planification* d'un groupe.

## La feuille de route {#the-roadmap}

*Planification > Feuille de route* montre les epics dans le temps, sur un Gantt simplifié : une ligne par epic, les epics enfants sous leur parent.

![La feuille de route du groupe Acme, avec l'avancement de chaque epic](/img/screenshots/fr/roadmap.webp)

- La partie vive d'une barre est ce qui est terminé : les epics et les tickets fermés, parmi tous ceux qu'il contient.
- Un epic fermé est vert. Un epic encore ouvert dont l'échéance est passée est *En retard*.
- Un epic sans date de début ou d'échéance s'estompe de ce côté.
- L'échelle est en semaines, en mois ou en trimestres.

## Créer un epic {#create-an-epic}

Dans *Planification > Epics*, choisissez *Nouvel epic*. Depuis la page d'un epic, *Ajouter* y crée un ticket ou un epic, *Ticket existant* et *Epic existant* en rattachent un. Un ticket a aussi son epic dans sa colonne de droite.

Un ticket ou un epic n'a qu'un parent. Il y a 7 niveaux d'epics au plus, et un epic ne peut pas être à l'intérieur de lui-même.

### Dates {#dates}

Chaque date est *Fixe*, ou *Hérité* des enfants : la première date de début et la dernière échéance des epics et des tickets directement à l'intérieur. Un ticket sans date prend celle de son jalon.

## Suivre et fermer les enfants {#follow-and-close-the-children}

![Un epic, avec ses epics et ses tickets](/img/screenshots/fr/epic.webp)

Le bouton rond de chaque enfant dit où il en est, et le change :

- une croix rouge : il n'est pas terminé. Un clic le ferme ;
- une coche verte : il est terminé. Un clic le rouvre.

Fermer un epic ferme aussi tous les epics et les tickets encore ouverts à l'intérieur, à tous les niveaux. Gitness demande d'abord, et dit combien il y en a.

![La confirmation, avant de fermer un epic avec ses tickets](/img/screenshots/fr/epic-close.webp)

:::warning
Rouvrir l'epic ne rouvre pas ses enfants : il faut les rouvrir séparément, un par un.
:::

Ce que vous ne pouvez pas changer, comme un ticket d'un projet où vous n'avez pas de rôle, reste ouvert, et Gitness vous le dit.

## Qui peut faire quoi {#who-can-do-what}

| | Rôle dans le groupe |
|---|---|
| Voir les epics | Tous ceux qui voient le groupe |
| Voir les epics confidentiels | Planificateur |
| Créer, changer et fermer | Planificateur |
| Supprimer | Propriétaire. Les enfants restent |

Un epic ne montre que les enfants que vous avez le droit de voir. Un epic confidentiel ne prend que des epics et des tickets confidentiels.

## API et ligne de commande {#api-and-command-line}

Les routes sont celles de GitLab : `/api/v4/groups/:id/epics`, avec `/epics` et `/issues` pour les enfants. Comme dans GitLab, `state_event=close` ferme l'epic seul. Pour fermer aussi tout ce qu'il contient :

```shell
curl -X POST -H "PRIVATE-TOKEN: $TOKEN" https://git.example.com/v1/groups/acme/epics/12/close
```

Avec la [ligne de commande](./cli.md) :

```shell
gitness epic ls --group acme --state opened
gitness epic create --group acme --title "Vendre dans cinq pays" --due-date 2027-05-26
gitness issue update 4 --project acme/shop --epic-id 31
gitness epic close-all 12 --group acme
```

L'[assistant et le serveur MCP](./ai.md) savent aussi utiliser les epics.
