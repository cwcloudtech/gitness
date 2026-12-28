---
description: "Le Web IDE de Gitness : ouvrez, modifiez et commitez les fichiers d'un projet git ou scion depuis le navigateur, avec une interface proche de VS Code."
tags:
  - gitness
---

# Web IDE

Depuis la version 1.15.0, le Web IDE ouvre tout un projet dans le navigateur, avec une interface proche de VS Code : vous modifiez plusieurs fichiers, puis vous les commitez ensemble. Il marche de la même façon sur un projet git et sur un projet [scion](./scion.md).

C'est une page de Gitness, faite avec Monaco, l'éditeur de VS Code. Il n'y a pas de serveur à installer, ni de code de VS Code lui-même.

![Les changements de deux fichiers dans le Web IDE, avec leur différence](/img/screenshots/fr/web-ide.webp)

## L'ouvrir {#open-it}

- **Web IDE**, sur la page d'un projet, d'un dossier ou d'un fichier.
- **Code > Ouvrir dans le Web IDE**, sur une merge request ouverte : sa branche s'ouvre.
- La touche `.` dans un projet.

Les adresses sont celles de GitLab : `/-/ide/project/<groupe>/<projet>/edit/<branche>/-/<fichier>`.

Il faut le rôle Developer pour modifier les fichiers. Les autres, et tout le monde sur un projet archivé, ne peuvent que les lire.

## Les fichiers {#the-files}

Un clic montre un fichier, un double clic garde son onglet ouvert. L'icône et la coloration viennent du nom du fichier, ou de sa première ligne pour un script sans extension. La barre d'état change le langage quand ce n'est pas le bon.

- **Un clic droit** dans l'explorateur crée, envoie, renomme ou supprime des fichiers et des dossiers.
- **`Ctrl`/`⌘` + `p`** ouvre un fichier par son nom, **`F1`** liste les commandes.
- **La recherche** couvre les fichiers de la branche et ce que vous n'avez pas encore commité.
- **Markdown et SVG** ont un aperçu.
- Un fichier qui n'est pas un texte en UTF-8 peut être renommé, remplacé ou supprimé, mais pas édité.

Ce que vous modifiez est gardé dans votre navigateur, par projet et par branche, jusqu'au commit. Rien n'est envoyé à Gitness avant, donc un autre navigateur ne l'a pas.

## Commiter {#commit}

La troisième vue, ou `Ctrl`/`⌘` + `s`, liste les changements. Un clic sur l'un d'eux montre la différence avec la branche.

1. Indexez des fichiers avec `+` pour ne commiter que ceux-là. Sans fichier indexé, tout est commité.
2. Écrivez le message.
3. Choisissez la branche actuelle ou une nouvelle, qui peut ouvrir sa merge request.

Une branche protégée où vous ne pouvez pas pousser, un tag ou un commit vont toujours sur une nouvelle branche.

Si la branche a avancé depuis que vous l'avez ouverte, sa nouvelle version est d'abord chargée. Quand un fichier que vous avez modifié y a aussi changé, le commit s'arrête et la différence s'ouvre : commitez à nouveau une fois la comparaison faite.

## Raccourcis clavier {#keyboard-shortcuts}

| | |
|---|---|
| `Ctrl`/`⌘` + `p` | Aller à un fichier |
| `F1` ou `Ctrl`/`⌘` + `Maj` + `p` | Les commandes |
| `Ctrl`/`⌘` + `s` | Commiter |
| `Ctrl`/`⌘` + `Maj` + `e`, `f`, `g` | Fichiers, recherche, changements |
| `Ctrl`/`⌘` + `b` | Barre latérale |
| `Ctrl`/`⌘` + `Maj` + `v` | Aperçu |
| `Alt` + `n`, `w`, `z` | Nouveau fichier, fermer l'onglet, retour à la ligne |
| `Alt` + `PageUp`, `PageDown` | Onglet précédent, onglet suivant |

Les autres sont dans les menus. Les touches que le navigateur garde pour lui, comme `Ctrl` + `n` et `Ctrl` + `w`, passent par `Alt`.

## Pas disponible {#not-available}

Il n'y a ni terminal, ni extension, ni débogueur, ni complétion qui connaît tout le projet. Pour cela, [clonez le projet](./git.md).
