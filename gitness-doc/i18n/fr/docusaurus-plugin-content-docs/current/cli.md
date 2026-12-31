---
title: "Ligne de commande pour Gitness et GitLab"
sidebar_label: "Ligne de commande"
description: "Installez et utilisez gitness, une ligne de commande pour Gitness et GitLab : projets, merge requests et pipelines au terminal, serveur MCP et agent IA."
tags:
  - gitness
  - CLI
---

# Ligne de commande

`gitness`, la ligne de commande de gitness, avec un serveur MCP et un agent IA. Elle utilise l'API REST v4 de GitLab : elle marche donc aussi avec un GitLab.

## Installer

### Homebrew

Première installation, sur macOS ou Linux :

```shell
brew tap gitness/gitness https://gitness.cwcloud.tech/oss/gitness.git
brew trust --formula gitness/gitness/gitness
brew install gitness
```

Mise à jour :

```shell
brew update
brew upgrade gitness
```

### Archive

Choisissez votre système dans le nom du fichier : `linux_amd64`, `linux_arm64`, `linux_arm`, `linux_386`, `darwin_amd64` ou `darwin_arm64`. Pour Windows, prenez `gitness_<version>_windows_amd64.zip` et mettez `gitness.exe` dans votre `PATH`. Les versions sont dans les [releases](https://gitness.cwcloud.tech/oss/gitness/-/releases).

```shell
version="1.9.3"
curl -L "https://gitness.cwcloud.tech/oss/gitness/-/releases/v${version}/downloads/gitness_${version}_linux_amd64.tar.gz" -o gitness_cli.tar.gz
mkdir gitness_cli && tar -xf gitness_cli.tar.gz -C gitness_cli
sudo ./gitness_cli/install.sh
```

`install.sh` accepte `--install-dir` et `--bin-dir`, et `--update` pour remplacer une version installée.

### Depuis les sources

```shell
cd gitness-cli
CGO_ENABLED=0 go build -ldflags "-X main.Version=1.9.3" -o gitness .
```

## Configurer

```shell
gitness configure   # demande l'adresse du serveur et un jeton d'accès personnel, et le format des résultats
gitness configure --url https://git.example.com --token glpat-...
gitness login   # les vérifie
```

Les réglages sont dans `~/.gitness/config` (`gitness configure ls`, `get`, `set`). La variable `GITNESS_<RÉGLAGE>` l'emporte sur le fichier : `GITNESS_URL`, `GITNESS_TOKEN`, `GITNESS_FORMAT` (le [format des résultats](#formats)), `GITNESS_PROJECT`.

## Les formats des résultats {#formats}

| Format | Ce qu'il affiche |
| --- | --- |
| `pretty` (par défaut) | Une liste est un tableau, et un objet une liste de champs |
| `raw`, ou `tabs` | Une ligne de titres, puis une ligne par objet, avec une tabulation entre les champs : pour `cut`, `awk` ou un tableur |
| `json` | Les objets entiers, pour `jq` |
| `yaml` | Les objets entiers aussi |

```
$ gitness issue ls
+-----+--------------------------+--------+-----------+-----------+-----------+--------+
| IID |          TITLE           | STATE  |  LABELS   | ASSIGNEES | MILESTONE | AUTHOR |
+-----+--------------------------+--------+-----------+-----------+-----------+--------+
|  12 | The total is wrong       | opened | bug       | ada       |           | ann    |
|   7 | Crash with an empty cart | opened | bug, todo | ada       | 1.4       | ann    |
+-----+--------------------------+--------+-----------+-----------+-----------+--------+
```

`gitness configure` demande celui par défaut, et `--output` (`-o`) en prend un autre pour une commande :

```shell
gitness configure set format yaml
gitness issue ls -o json
gitness issue ls -o raw | cut -f 1,2
```

Dans un petit terminal, le tableau laisse de côté ses dernières colonnes, et dit lesquelles. Un long texte est coupé après quatre lignes, sauf dans les commentaires. Les autres formats ne coupent jamais rien.

Avant la version 1.15.12, `pretty` affichait une liste avec une ligne par champ. `-o table`, sans bordures, marche toujours.

## L'interface dans le terminal {#tui}

`gitness tui` ouvre une interface dans le terminal, pour parcourir les groupes et les projets comme dans k9s, avec les touches de fonction de Midnight Commander.

```shell
gitness tui              # le projet du dépôt git courant, sinon tous vos projets
gitness tui team/demo
```

- `0` à `9` entrent dans un groupe, comme dans un namespace de k9s : le numéro de chacun est en haut. `:projects team/tools` entre dans n'importe quel autre, et `:groups` les montre tous.
- `Entrée` ouvre une ligne : un projet, puis ses fichiers, ses commits, ses contributeurs, ses branches, ses merge requests, ses issues, ses pipelines, ses jobs et leurs logs. `Échap` revient en arrière, et `d` montre les détails.
- Sur un contributeur, `Entrée` montre ses commits. Sur un fichier, `c` montre son historique.
- `e` sur un fichier l'ouvre dans `$VISUAL` ou `$EDITOR`, puis demande le message et la branche du commit. Une branche qui n'existe pas est créée. Si le commit est refusé, votre texte est gardé, et son chemin est affiché.
- `/` filtre les lignes, puis `Entrée` cherche sur le serveur.
- `:` ouvre une vue, ou n'importe quelle autre commande de `gitness` à partir de quelques lettres : elle demande ses arguments, avec le projet déjà rempli.
- `?` donne toutes les touches. Tout ce qui change quelque chose est demandé avant.
- Les secrets sont masqués, aussi dans ce qu'affichent les commandes : `x` les montre, pour un nouveau jeton qui n'est donné qu'une fois.

Avec le jeton d'un administrateur, elle montre tous les groupes et les projets du serveur, tous les runners et les utilisateurs. Avec un autre, elle montre les vôtres, et `a` montre tous ceux que vous pouvez voir.

Depuis la version 1.15.14, elle marche aussi dans le navigateur, dans le [Web cli](#web-cli) et dans le [terminal du Web IDE](./web-ide.md#terminal), sur le projet de la page :

- `e` ouvre le fichier dans un éditeur de la page. `Ctrl`/`⌘` + `s` l'enregistre, puis le message et la branche du commit sont demandés. Si vous fermez l'éditeur sans enregistrer, éditez de nouveau le fichier pour retrouver votre texte.
- Un clic sur une ligne la choisit, un deuxième l'ouvre, et la molette parcourt la liste.
- Toutes les touches vont à l'interface, `Échap` aussi : `F10` ou `Ctrl` + `c` la quitte, et rend le terminal.

## Dans le navigateur {#web-cli}

**Web cli** dans la barre latérale ouvre un terminal avec cette ligne de commande, sans rien à installer ni à configurer. L'entrée est juste au-dessus d'*Administration*, et dans la recherche (`Ctrl`/`⌘` + `k`).

Depuis la version 1.15.5, il a tous les outils du [terminal du Web IDE](./web-ide.md#terminal) : `git`, `ls`, `cat`, `find`, `grep`, `sed`, `awk`, [`python`](./web-ide.md#python)… `help` en donne la liste. Tout tourne dans votre navigateur, [sans machine dans le cloud](./web-ide.md#no-cloud-machine).

![Le Web cli sur un projet, avec Python, git et gitness](/img/screenshots/fr/web-cli.webp)

```shell
grep -rn "total" src
sed -i 's/n \* 2/n * 3/' src/main.go
git switch -c fix
git commit -am "Triple le total"
gitness mr create --source-branch fix --title "Triple le total"
```

- **Depuis la page d'un projet**, il s'ouvre sur ses fichiers, sur la branche par défaut : `git switch` en prend une autre. `git commit` envoie les changements au serveur. Ceux que vous ne commitez pas restent dans votre navigateur, branche par branche : ils sont aussi dans le [Web IDE](./web-ide.md). `gitness` porte sur ce projet, dont le nom est dans le titre. `--project` en prend un autre.
- **Ailleurs**, il s'ouvre sur un dossier vide, pour `gitness`, `python` et les tubes. Ses fichiers disparaissent à la fermeture de la fenêtre, et il n'y a pas de `git`.
- Vous êtes déjà authentifié : Gitness crée un jeton d'accès avec vos droits, nommé `web-cli-` suivi de 6 caractères. Il est valable 2 heures, et révoqué dès que vous fermez la fenêtre ou la page.
- `Tab` complète, les flèches parcourent l'historique, `Ctrl` + `c` arrête une commande, et `Échap` ferme la fenêtre, sauf dans [`gitness tui`](#tui).
- Le navigateur ne télécharge `gitness`, `awk` et `python` [qu'à leur première utilisation](./web-ide.md#what-it-downloads).

Il ne voit pas les fichiers de votre machine. `gitness configure`, `gitness scion` et `gitness ai` n'y marchent pas.

## Utiliser

```shell
gitness project create demo --group team --readme
gitness project clone team/demo && cd demo

gitness issue create --title "It's broken" --labels bug --assignees ada
gitness mr create --draft                 # depuis la branche actuelle
gitness commit ls --author Alice --every-branch   # dans le projet
gitness commit count main                # son nombre de commits
gitness commit contributors               # les plus gros d'abord
gitness mr checkout 12
gitness mr merge 12 --squash

gitness pipeline run --variable DEBUG=1
gitness pipeline watch                    # échoue si le pipeline échoue
gitness job log 345 --follow
gitness job artifacts 345

gitness variable create --key TOKEN --value ... --masked --protected
gitness bump-rule ls                      # les GitOps bump rules
gitness mirror-rule ls                    # les mirror rules
gitness skill sync                        # les skills des agents IA
gitness registry ls                       # les images et les charts
gitness package ls --type npm
gitness issue ls --all -o json | jq '.[].title'
gitness api /projects/{project}/languages # n'importe quelle autre route
```

Pour les [projets scion](./scion.md), `gitness scion` est un client complet : `clone` (entier, ou [seulement certains dossiers](./scion.md#ne-récupérer-que-certains-dossiers)), `commit`, `amend`, `rebase`, `land`, `mr`…

Dans un clone, le projet est celui d'`origin` ; ailleurs, `--project groupe/nom`. Les commandes : `project`, `group`, `issue` (les tickets), `label`, `board`, `milestone`, `epic`, `mr`, `branch`, `commit`, `tag`, `release`, `package`, `registry`, `store`, `pages`, `pipeline`, `job`, `variable`, `skill`, `runner`, `schedule`, `webhook`, `integration`, `user`, `token`, `application` et `api`. `--help` donne le reste.

Ce qui demande un administrateur est à part, sous `gitness admin` : `user`, `token`, `runner`, `variable`, `webhook`, `integration`, `settings`, `ip`, `audit`, `backup`, `storage`, `application`, `vault`, `infrastructure`, `appearance` et `metrics`.

```shell
gitness admin user ls --blocked
gitness admin user approve 12
gitness admin user memberships 12
gitness admin user update 12 --instance-role external_reporter
gitness admin user reset-mfa 12
gitness admin runner ls --all
gitness admin runner create --description shared --run-untagged
gitness admin settings update --signup-enabled=false --require-mfa
gitness admin backup create
gitness admin storage show
gitness admin remote import 1
gitness project update my-group/my-project --logo logo.png
gitness admin appearance update --theme blue --logo-file logo.svg --custom-css-file acme.css
gitness admin metrics ls --search http --label status=500
```

### Les réglages du cache

`gitness scion` [ne télécharge les fichiers des projets scion qu'une fois](./scion.md#ne-télécharger-les-fichiers-quune-fois) par machine :

| Réglage | Défaut | |
| --- | --- | --- |
| `scion_local_cache_mb` | `2048` | La taille du cache, en mégaoctets. `0` : pas de cache |
| `scion_local_cache_path` | le dossier des caches de votre utilisateur, puis `gitness/scion` | `~/Library/Caches` sur macOS, `~/.cache` sur Linux, `%LocalAppData%` sur Windows |

Comme les autres, ils se donnent dans l'environnement (`GITNESS_SCION_LOCAL_CACHE_MB`) ou avec `gitness configure set`.

## IA

```shell
export GITNESS_ANTHROPIC_API_KEY=...
gitness ai agent --provider anthropic -p "Which pipelines failed today, and why?"
gitness ai agent -i          # une conversation
gitness ai web-agent         # le même en HTTP, sur 127.0.0.1:8081
gitness ai mcp               # le serveur MCP, sur http://127.0.0.1:8080/mcp
gitness ai mcp --stdio       # le même pour un client qui le démarre
```

L'agent exécute les commandes avec votre jeton, et ce qu'elles répondent part chez le fournisseur d'IA. Il demande avant chaque modification :

* dans un terminal, `y` l'accepte. Dans un script, les modifications sont refusées, sauf si `--yes` est donné ;
* l'agent web termine sa réponse par la modification à faire, et la fait quand le message suivant est `yes` ;
* dans un commentaire (`!gitness <question>`), il ne modifie jamais rien, à part publier sa réponse.

Le serveur MCP exécute ce que demande son client : chaque outil dit s'il ne fait que lire (`readOnlyHint`) ou s'il détruit (`destructiveHint`), et c'est le client qui demande confirmation. Les noms des outils d'administration commencent par `admin_`, les autres par `gitness_` : les premiers ne sont proposés, aux clients MCP et à l'agent, qu'avec le jeton d'un administrateur.

| Réglage | Défaut | |
| --- | --- | --- |
| `default_ai_provider` | `openai` | `openai`, `openrouter`, `google`, `deepseek`, `anthropic`, `mistral`, `cwcloud`, `litellm` ou `litellm-oidc-pkjwt` |
| `default_ai_model` | celui du fournisseur | |
| `<fournisseur>_api_key`, `<fournisseur>_base_url` | , l'adresse publique | `gemini_...` pour google |
| `litellm_standard`, `litellm_base_url`, `litellm_api_key`, `litellm_model` | `openai` | Une passerelle avec l'API d'`openai` ou d'`anthropic` |
| `litellm_oidc_pkjwt_standard`, `_base_url`, `_token_url`, `_credentials_b64`, `_client_id`, `_key_id`, `_p12_password`, `_scopes` | `openai` | La même avec un jeton OIDC, obtenu avec un JWT signé. Sans adresse de jeton (`_token_url`), c'est le JWT lui-même qui est envoyé |
| `cli_ai_api_key` | | La clé que demandent l'agent web et le serveur MCP, dans `X-Api-Key` ou en Bearer |
| `cors_enabled`, `cors_allowed_origins` | `false`, `["*"]` | Pour les pages web |
| `web_agent_name` | `gitness` | Le nom à appeler dans un commentaire |
| `webhook_secret` | | Le jeton secret du webhook des commentaires |

`AI_PROVIDER_ADDITIONAL_HEADERS`, un objet JSON, ajoute des en-têtes aux requêtes envoyées au fournisseur.

L'agent web prend `POST /` avec `{"message": "..."}` ou `{"messages": [{"role": "user", "message": "..."}]}`, et répond `{"status": "ok", "message": "...", "usage": {...}}`. Pour les commentaires, ajoutez un webhook sur `http://<agent web>/gitlab` avec les événements de commentaire et un jeton secret. Quiconque peut commenter fait ses demandes avec le jeton de l'agent : donnez-lui-en un qui ne peut que lire les projets concernés.
