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

## Terminal {#terminal}

Depuis la version 1.15.1, `Ctrl` + `` ` `` ouvre un terminal sous l'éditeur, tout comme **Vue > Terminal** et son bouton dans la barre d'état.

![Le terminal du Web IDE, avec git et gitness](/img/screenshots/fr/web-ide-terminal.webp)

`+` ouvre d'autres terminaux, chacun dans son onglet avec son dossier, son historique et sa commande. `Ctrl` + `Maj` + `` ` `` le fait au clavier.

Il tourne entièrement dans votre navigateur : il n'y a pas de machine derrière. Il travaille sur les fichiers du Web IDE, avec ce que vous n'avez pas encore commité. Le `*` après la branche signale des changements à commiter.

| | |
|---|---|
| Fichiers | `ls`, `cd`, `pwd`, `cat`, `head`, `tail`, `wc`, `find`, `grep` |
| Texte | `sed`, `awk`, `sort`, `uniq`, `xargs`, `echo` |
| Modifications | `touch`, `mkdir`, `cp`, `mv`, `rm`, `sed -i` |
| Git | `git status`, `diff`, `add`, `restore`, `reset`, `rm`, `mv`, `commit`, `log`, `show`, `branch`, `switch`, `checkout`, `pull`, `push`, `tag`, `remote`, `grep` |
| Gitness | `gitness`, la [ligne de commande](./cli.md), sur le projet et la branche ouverts |

`|`, `>`, `>>`, `<`, `&&`, `||`, `;` et les noms avec `*` marchent. `Tab` complète les commandes, les fichiers, les branches et les sous-commandes de `gitness`. Les flèches parcourent l'historique, et `Ctrl` + `c` arrête une commande.

```shell
grep -rl ancienNom src | xargs sed -i 's/ancienNom/nouveauNom/g'
git diff
git switch -c renommage
git commit -am "Renomme ancienNom"
gitness mr create --title "Renomme ancienNom"
```

`git` marche pareil sur un projet scion. Deux choses changent par rapport à celui de votre machine :

- `git commit` envoie tout de suite le commit sur la branche, donc `git push` n'a plus rien à envoyer. Sans fichier indexé, il ne commite rien, sauf avec `-a`.
- `merge`, `rebase`, `stash` et `clone` n'y sont pas. Une merge request fait le merge, et chaque branche garde ses propres changements.

`gitness configure`, `gitness scion` et `gitness ai` ont besoin d'une machine : ils n'y sont pas non plus.

### Son jeton {#its-token}

À chaque ouverture d'un terminal, Gitness crée un jeton d'accès pour `git` et `gitness`, avec vos droits. Il s'appelle `web-ide-` suivi de 6 caractères et il est valable 2 heures. Il est révoqué quand vous fermez l'onglet, le terminal ou la page. Si le terminal reste ouvert plus longtemps, un nouveau le remplace. Le jeton ne va jamais dans les fichiers ni dans l'historique du terminal.

### Ce qu'il télécharge {#what-it-downloads}

`gitness` (4 Mo) et `awk` (1,4 Mo) sont compilés en WebAssembly. Le navigateur ne télécharge chacun qu'à sa première utilisation, jamais à l'ouverture d'une page de Gitness.

Si vous servez l'interface avec votre propre proxy et une `Content-Security-Policy`, autorisez `'wasm-unsafe-eval'` dans `script-src` pour `/assets/cli.worker-*.js`. L'image de Gitness le fait déjà, pour ce seul fichier.

## Raccourcis clavier {#keyboard-shortcuts}

| | |
|---|---|
| `Ctrl`/`⌘` + `p` | Aller à un fichier |
| `F1` ou `Ctrl`/`⌘` + `Maj` + `p` | Les commandes |
| `Ctrl`/`⌘` + `s` | Commiter |
| `Ctrl`/`⌘` + `Maj` + `e`, `f`, `g` | Fichiers, recherche, changements |
| `Ctrl`/`⌘` + `b` | Barre latérale |
| `Ctrl` + `` ` `` ou `Ctrl`/`⌘` + `j` | Terminal |
| `Ctrl` + `Maj` + `` ` `` ou `Alt` + `t` | Nouveau terminal |
| `Ctrl`/`⌘` + `Maj` + `v` | Aperçu |
| `Alt` + `n`, `w`, `z` | Nouveau fichier, fermer l'onglet, retour à la ligne |
| `Alt` + `PageUp`, `PageDown` | Onglet précédent, onglet suivant |

Les autres sont dans les menus. Les touches que le navigateur garde pour lui, comme `Ctrl` + `n` et `Ctrl` + `w`, passent par `Alt`.

## Pas disponible {#not-available}

Il n'y a ni extension, ni débogueur, ni complétion qui connaît tout le projet. Le terminal n'a pas d'autres programmes que ceux ci-dessus : rien ne compile ni ne lance votre projet. Pour cela, [clonez le projet](./git.md).
