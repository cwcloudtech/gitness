---
title: "Thèmes, logos et CSS personnalisé"
sidebar_label: "Apparence"
description: "Donnez à votre instance Gitness vos couleurs, votre logo, votre nom et votre CSS depuis l'administration, à la main, par l'API ou avec l'aide d'une IA."
tags:
  - gitness
  - appearance
---

# Apparence

*Administration > Apparence* donne à l'instance vos couleurs, votre logo et votre nom.

## Qui l'emporte

1. Le CSS personnalisé, sur tout le reste.
2. Le thème que l'utilisateur a choisi dans *Préférences*.
3. Le thème par défaut de l'instance, pour les visiteurs et ceux qui n'ont rien choisi.

Dans ses préférences, *Utiliser l'apparence de l'instance* ramène un utilisateur au thème par défaut.

## Thème par défaut

Le mode (clair, sombre, ou celui du système), l'un des six thèmes, et les couleurs du code en mode clair et en mode sombre.

Un utilisateur qui avait dans GitLab un autre thème que celui par défaut le garde : il compte comme son choix.

## Logos et nom

| | Où |
|---|---|
| Barre du haut | Sur toutes les pages, 28 pixels de haut |
| Page de connexion | 240 pixels de large au plus |
| Icône de l'onglet | Dans le navigateur |
| Nom à côté du logo | Dans la barre du haut, et dans le titre des onglets |

PNG, JPEG, GIF, WebP, ICO ou SVG, 1 Mio au plus. Une image WebP est enregistrée en PNG, qui s'ouvre partout. Avec un seul des deux premiers logos, il sert aux deux endroits. Après une [migration depuis GitLab](./migrate-from-gitlab.md), le titre et les logos de sa page *Apparence* sont repris.

## Logo d'un projet ou d'un groupe {#projects}

*Paramètres > Général* d'un projet, pour ses mainteneurs, ou d'un groupe, pour ses propriétaires : *Choisir un fichier* envoie un logo ou remplace l'actuel, et *Retirer* remet la première lettre du nom. Il s'affiche dans les listes, le menu et en haut des pages.

PNG, JPEG, GIF, BMP, ICO ou WebP, 200 Kio au plus, et 192 × 192 pixels est la meilleure taille. Une image WebP est enregistrée en PNG, réduite à 512 pixels si elle est plus grande. Le logo d'un projet privé n'est visible que par ceux qui voient le projet.

```shell
curl --request PUT --header "PRIVATE-TOKEN: <token>" --form "avatar=@logo.png" "https://gitness.example.com/api/v4/projects/42"
gitness group update my-group --logo logo.png
```

Une valeur vide le retire : `--form "avatar="`, ou `--logo ""`.

## CSS personnalisé

L'éditeur colore le CSS, et *Aperçu* le montre sur votre page seulement, avant de l'enregistrer. Un CSS avec une accolade, un guillemet ou un commentaire non fermé est refusé, avec sa ligne.

Changez les variables plutôt que les classes : quelques lignes suffisent pour toute l'interface.

```css
/* Couleurs d'Acme */
:root { --accent: #0f766e; --accent-hover: #0b5f59; --on-accent: #fff; --accent-text: #0b5f59; --nav: #e8f3f2; }
[data-theme="dark"] { --accent-hover: #14918a; --accent-text: #5eead4; --nav: #0b1f1e; }
```

| Variable | |
|---|---|
| `--accent`, `--accent-hover`, `--on-accent` | Les boutons : fond, au survol, texte |
| `--accent-text` | La couleur d'accent utilisée comme texte |
| `--nav` | La barre du haut et le menu latéral |
| `--panel`, `--soft`, `--raised` | La page, les en-têtes des blocs, les menus |
| `--text`, `--muted`, `--link`, `--line` | Les textes, les liens, les lignes |

Réglez le mode sombre à part, avec `[data-theme="dark"]` : un `--nav` clair rend les textes du mode sombre illisibles. `@import` et les polices d'un autre site sont bloqués.

Si un CSS cache l'interface, retirez-le avec la [ligne de commande](./cli.md) :

```shell
gitness admin appearance update --custom-css ""
```

## Moteurs de recherche {#search-engines}

Par défaut, une instance demande aux moteurs de recherche de ne pas l'indexer : ses pages disent `noindex`, et elle n'a pas de sitemap. Pour une instance dont les projets publics doivent être trouvés, désactivez *Demander aux moteurs de recherche de ne pas indexer cette instance*. Alors :

- la page d'accueil, *Explorer*, et les groupes et projets publics peuvent être indexés, avec leur description et leur README
- `/sitemap.xml` les liste, sans les forks, et `/robots.txt` donne son adresse

Les projets privés et internes n'y sont jamais, quel que soit le réglage.

`GITNESS_NOINDEX` donne la valeur à utiliser tant qu'un administrateur n'a pas choisi. Avec la ligne de commande :

```shell
gitness admin appearance update --noindex=false
```

## Avec une IA

L'[assistant](./ai.md), et n'importe quel client du serveur MCP, peut le faire pour un administrateur : « donne à l'instance les couleurs de ce site, avec ce SVG comme logo ». Ils ont un outil, `gitness_appearance`, et un guide, la skill `appearance`, avec les variables, les classes et les règles pour que l'interface reste lisible. L'assistant demande avant chaque modification.

## API

`GET` et `PUT /v1/appearance` : seul ce qui est envoyé change, et une valeur vide revient à celle de Gitness.

```shell
curl --request PUT --header "PRIVATE-TOKEN: <jeton>" \
  --form "theme=blue" --form "header_logo=@logo.svg" \
  "https://gitness.example.com/v1/appearance"
```

La route de GitLab, `/api/v4/application/appearance`, marche pour le titre, la description et les logos.
