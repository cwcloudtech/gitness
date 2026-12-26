---
title: "Runners CI/CD : Docker, Kubernetes, shell et plus"
sidebar_label: "Runners"
description: "Installez le runner de CI léger de Gitness, écrit en Go, ou gardez votre gitlab-runner. Exécuteurs Docker, Kubernetes, shell, SSH, autoscaling et plus."
tags:
  - gitness
  - CI/CD
---

# Runners

Un runner de CI léger, en Go. Il parle le protocole des runners de GitLab : il marche avec gitness et avec un GitLab, et gitness accepte aussi le `gitlab-runner` officiel.

## Le démarrer

Créez un runner (projet, groupe ou administration > CI/CD > Runners, ou `gitness runner create --type instance_type`) et donnez son jeton :

```shell
docker run -d --name gitness-runner --restart unless-stopped --stop-timeout 3700 \
  -e GITNESS_URL=https://git.example.com -e GITNESS_RUNNER_TOKEN=glrt-... \
  -v /var/run/docker.sock:/var/run/docker.sock -v gitness-runner-data:/data \
  rg.fr-par.scw.cloud/gitness-rricsn/gitness-runner:latest
```

La même image tourne à côté de chaque job, pour récupérer les sources, le cache et les artefacts.

### Sur une machine, avec un paquet

Une release a un `.deb` et un `.rpm` (amd64, arm64, 386, armv6), pour l'exécuteur `shell` par défaut :

```shell
apt install ./gitness-runner_1.0.0_linux_amd64.deb     # ou : dnf install ./gitness-runner_1.0.0_linux_amd64.rpm
vi /etc/gitness-runner/gitness-runner.env              # GITNESS_URL et GITNESS_RUNNER_TOKEN
systemctl enable --now gitness-runner
journalctl -u gitness-runner -f
```

Le service tourne avec l'utilisateur `gitness-runner`, dont le dossier personnel, `/var/lib/gitness-runner`, contient les sources et les caches. Il ne démarre pas sans jeton. Une mise à jour garde la configuration, et redémarre le service une fois les jobs en cours terminés.

### Avec le binaire seul

`gitness-runner-<système>-<architecture>` d'une release (Linux, macOS, Windows), ou `CGO_ENABLED=0 go build -ldflags "-X main.version=1.0.0" .`, puis `GITNESS_RUNNER_EXECUTOR=shell ./gitness-runner`. Les jobs de l'exécuteur `shell` ont les droits du runner sur la machine, qui doit avoir git (et git-lfs).

`SIGTERM` arrête de demander des jobs et attend ceux en cours ; un second les interrompt.

| Commande | |
| --- | --- |
| `gitness-runner` | Prend des jobs et les exécute |
| `gitness-runner version` | La version |
| `gitness-runner help` | |
| `gitness-runner helper` | Une étape d'un job, pour le runner lui-même |

## Les suivre et les associer

*Administration > CI/CD > Runners* filtre les runners par texte, tags, type, statut, pause, version et créateur. Chaque runner montre les jobs qu'il fait en ce moment, avec leur pipeline et leur projet. Dans les pages d'un projet ou d'un groupe, vous ne voyez que les jobs des projets où vous êtes au moins rapporteur.

Les administrateurs et les propriétaires du groupe ou du projet d'un runner ont une page pour lui, avec son état, ses réglages et ses jobs. La page d'un job y mène. Pour les propriétaires du projet, chaque tag d'un job mène aux runners avec ce tag que le projet peut utiliser.

*Modifier* donne un runner de projet à d'autres projets, ou le leur retire, et de même pour un runner de groupe et d'autres groupes. Il faut le rôle de mainteneur sur les deux projets, ou de propriétaire sur les deux groupes, et seul un administrateur peut le faire pour un runner verrouillé. Un runner garde au moins un projet ou un groupe, et un runner de l'instance travaille pour tout le monde.

GitLab ne connaît qu'un groupe par runner : laissez chaque runner dans un seul groupe si vous pensez y revenir.

## Exécuteurs

| `GITNESS_RUNNER_EXECUTOR` | Où tournent les jobs |
| --- | --- |
| `docker` (par défaut) | Dans des conteneurs, avec `image` et `services` |
| `docker-windows` | Pareil dans des conteneurs Windows, avec PowerShell |
| `docker-autoscaler` | Dans les conteneurs de machines créées à la demande |
| `kubernetes` | Dans des pods, avec `image` et `services` |
| `shell` | Sur la machine du runner |
| `ssh` | Sur une autre machine |
| `instance` | Sur des machines créées à la demande |
| `virtualbox`, `parallels` | Dans une machine virtuelle clonée de la vôtre |
| `custom` | Là où le disent vos programmes, comme avec l'exécuteur custom de GitLab |

Un processus est un seul runner avec un seul exécuteur : démarrez-en plusieurs pour avoir plusieurs runners, chacun avec son propre `GITNESS_RUNNER_DATA`.

Ce qui a été testé : `docker`, `shell`, `ssh`, `custom`, `kubernetes` (sur kind) et `docker-autoscaler` avec de vrais jobs, `instance` avec des conteneurs en guise de machines. **`virtualbox` et `parallels` n'ont été testés qu'avec de faux programmes `VBoxManage` et `prlctl`, et `docker-windows` pas du tout.**

## Le configurer

| Variable | Défaut | |
| --- | --- | --- |
| `GITNESS_URL` | `http://localhost:8080` | Le serveur |
| `GITNESS_RUNNER_TOKEN` | | Le jeton du runner, `glrt-...` |
| `GITNESS_RUNNER_REGISTRATION_TOKEN` | | Enregistre plutôt un runner au premier démarrage ; son jeton est gardé dans le dossier de données |
| `GITNESS_RUNNER_NAME`, `_TAGS`, `_RUN_UNTAGGED`, `_LOCKED`, `_MAX_TIMEOUT` | le nom de l'hôte, aucun, `true` sans tags, `false`, aucun | Pour cet enregistrement seulement |
| `GITNESS_RUNNER_CLONE_URL` | `GITNESS_URL` | Le serveur tel que les conteneurs des jobs l'atteignent |
| `GITNESS_RUNNER_DATA` | `~/.gitness-runner`, `/data` dans l'image | |
| `GITNESS_RUNNER_CONCURRENCY` | `1` | Nombre de jobs en même temps |
| `GITNESS_RUNNER_CHECK_INTERVAL` | `3` | Secondes entre deux demandes |
| `GITNESS_RUNNER_SHUTDOWN_TIMEOUT` | `3600` | Secondes laissées aux jobs en cours |
| `GITNESS_RUNNER_OUTPUT_LIMIT` | `4096` | Ko d'un journal |
| `GITNESS_RUNNER_TLS_CA_FILE` | | L'autorité du certificat du serveur |
| `GITNESS_RUNNER_METRICS_ADDR` | `:9252` | `/metrics` (Prometheus) et `/health`, ou `off` |
| `GITNESS_OTEL_ENDPOINT` | | OTLP en HTTP, par exemple `http://collector:4318` |
| `LOG_LEVEL`, `LOG_FORMAT` | `info`, `json` | ou `text` |
| `GITNESS_RUNNER_EXECUTOR` | `docker` | Voir plus haut |
| `GITNESS_RUNNER_SHELL` | `bash`, `powershell` sous Windows | Celui des exécuteurs `shell` et `custom`. `pwsh` et `powershell` donnent des scripts PowerShell à tous les exécuteurs |
| `GITNESS_RUNNER_BUILDS_DIR` | `/builds`, `<données>/builds` avec `shell`, `C:/builds` avec `docker-windows`, sinon `/var/tmp/gitness-runner/builds` | |
| `GITNESS_RUNNER_CACHE_DIR` | un volume avec des conteneurs, `<données>/cache` avec `shell`, sinon `/var/tmp/gitness-runner/cache` | Un dossier là où tournent les jobs |
| `GITNESS_RUNNER_ENVIRONMENT` | | Variables données à chaque job, `{"NOM": "valeur"}`. Celles du job l'emportent |
| `GITNESS_RUNNER_PRE_GET_SOURCES_SCRIPT` | | Commandes avant la récupération des sources |
| `GITNESS_RUNNER_PRE_BUILD_SCRIPT`, `GITNESS_RUNNER_POST_BUILD_SCRIPT` | | Commandes avant et après le script |

Avec `docker`, `docker-windows`, `docker-autoscaler` et `kubernetes` :

| Variable | Défaut | |
| --- | --- | --- |
| `GITNESS_RUNNER_IMAGE` | `alpine:3.22` | Celle des jobs sans `image` |
| `GITNESS_RUNNER_HELPER_IMAGE` | l'image publiée elle-même, sinon `gitness-runner:<version>` | L'image à côté de chaque job, pour les exécuteurs avec conteneurs. À donner avec un paquet ou un binaire : `<registre>/gitness-runner:<version>` |
| `GITNESS_RUNNER_PULL_POLICY` | `if-not-present` | `always`, `if-not-present`, `never`, ou plusieurs à essayer tour à tour |
| `GITNESS_RUNNER_ALLOWED_PULL_POLICIES` | la précédente | Ce qu'un job peut demander |
| `GITNESS_RUNNER_PRIVILEGED` | `false` | Pour docker in docker. Les jobs sont alors root sur l'hôte |
| `GITNESS_RUNNER_MEMORY`, `_CPUS` | | Limites d'un job, par exemple `2g`, `1.5` |
| `GITNESS_RUNNER_ALLOWED_IMAGES`, `GITNESS_RUNNER_ALLOWED_SERVICES` | tout | Motifs : `registry.example.com/**,ruby:*` |
| `GITNESS_RUNNER_EXTRA_HOSTS` | | `nom:ip,...` |
| `GITNESS_RUNNER_SERVICES_TIMEOUT` | `30` | Secondes d'attente des services |
| `DOCKER_HOST`, `DOCKER_CERT_PATH` | `unix:///var/run/docker.sock`, `npipe:////./pipe/docker_engine` sous Windows | |
| `GITNESS_RUNNER_NETWORK` | un par job | Un réseau docker existant |
| `GITNESS_RUNNER_VOLUMES` | | `/hôte:/conteneur[:ro],...`, ou `/conteneur` pour un volume |
| `GITNESS_RUNNER_DOCKER_HOST_CONFIG` | | Les autres options de docker, fusionnées dans le `HostConfig` de son API : `{"CapAdd": ["NET_ADMIN"], "ShmSize": 1073741824, "Dns": ["10.0.0.2"]}` |

`docker-windows` a besoin d'une image helper pour Windows, avec git et `gitness-runner.exe` dans le `PATH` : aucune n'est publiée.

### kubernetes

Le cluster est celui de `GITNESS_RUNNER_KUBERNETES_URL`, sinon de `GITNESS_RUNNER_KUBERNETES_KUBECONFIG`, sinon celui où se trouve le runner, sinon celui de `kubectl` (`KUBECONFIG`, `~/.kube/config`). Le runner doit pouvoir créer et supprimer des pods et des secrets, et utiliser pods/exec et pods/log.

| Variable, après `GITNESS_RUNNER_KUBERNETES_` | Défaut | |
| --- | --- | --- |
| `URL`, `TOKEN`, `CA_FILE` | | |
| `KUBECONFIG`, `CONTEXT` | , l'actuel | Avec des certificats, un jeton ou un programme (`exec`) |
| `NAMESPACE` | celui du pod ou du contexte, sinon `default` | |
| `SERVICE_ACCOUNT` | | Sans lui, les jobs n'ont aucun jeton du cluster |
| `CPU_REQUEST`, `CPU_LIMIT`, `MEMORY_REQUEST`, `MEMORY_LIMIT`, `EPHEMERAL_STORAGE_REQUEST`, `EPHEMERAL_STORAGE_LIMIT` | `GITNESS_RUNNER_CPUS` et `_MEMORY` pour les limites | Du job. Avec `SERVICE_` ou `HELPER_` devant : des services, du helper |
| `<l'une d'elles>_OVERWRITE_MAX_ALLOWED` | | Le maximum qu'un job peut demander avec sa variable `KUBERNETES_<l'une d'elles>` |
| `NODE_SELECTOR` | | `clé=valeur,...` |
| `TOLERATIONS` | | `clé=valeur:effet,...`, la valeur et l'effet étant facultatifs |
| `PULL_SECRETS` | | Noms de secrets |
| `CACHE_CLAIM` | | Un volume claim pour le cache |
| `RUNTIME_CLASS`, `PRIORITY_CLASS` | | |
| `POD_LABELS`, `POD_ANNOTATIONS` | | `clé=valeur,...` |
| `POD_SPEC` | | JSON fusionné dans la spec des pods, pour le reste : `{"affinity": {...}, "containers": [{"name": "build", "securityContext": {...}}]}`. Les conteneurs sont `build`, `helper` et `service-<n>` |
| `POD_TIMEOUT` | `300` | Secondes |
| `NAMESPACE_OVERWRITE_ALLOWED`, `SERVICE_ACCOUNT_OVERWRITE_ALLOWED`, `NODE_SELECTOR_OVERWRITE_ALLOWED` | | Expressions régulières de ce qu'un job peut demander avec `KUBERNETES_NAMESPACE_OVERWRITE`, `KUBERNETES_SERVICE_ACCOUNT_OVERWRITE` et `KUBERNETES_NODE_SELECTOR_<nom>` |

### ssh

| Variable, après `GITNESS_RUNNER_SSH_` | Défaut | |
| --- | --- | --- |
| `HOST`, `PORT`, `USER` | , `22`, `root` | |
| `IDENTITY_FILE`, `PASSWORD` | | Une clé privée sans phrase secrète, ou un mot de passe |
| `KNOWN_HOSTS_FILE` | `~/.ssh/known_hosts` | |
| `DISABLE_STRICT_HOST_KEY_CHECKING` | `false` | Accepte n'importe quelle machine : seulement pour celles qui viennent d'être créées |
| `TIMEOUT` | `180` | Secondes d'attente d'une machine qui démarre |

La machine est un Unix avec git. Le runner s'y copie lui-même, dans `~/.gitness-runner/bin`. Pour une autre plateforme, mettez le binaire de la release dans `GITNESS_RUNNER_HELPER_DIR` (`/usr/share/gitness-runner`), par exemple `gitness-runner-linux-arm64`. Sans lui, les jobs n'ont que leurs sources : ni LFS, ni caches, ni artefacts.

Ces variables sont aussi celles d'`instance`, `docker-autoscaler`, `virtualbox` et `parallels`.

### instance et docker-autoscaler

Le runner crée et supprime les machines avec vos commandes (`sh -c`), quoi qu'elles appellent : la ligne de commande d'un cloud, Terraform, `docker-machine`... Les plugins de GitLab (fleeting) ne sont pas pris en charge. Le nom de la machine est dans `GITNESS_INSTANCE_NAME`, et son adresse dans `GITNESS_INSTANCE_ADDRESS`.

| Variable, après `GITNESS_RUNNER_INSTANCE_` | Défaut | |
| --- | --- | --- |
| `CREATE_COMMAND` | | Crée une machine. Le dernier mot qu'elle affiche est l'adresse, `hôte` ou `hôte:port` |
| `REMOVE_COMMAND` | | La supprime |
| `LIST_COMMAND` | | Affiche un nom par ligne, et l'adresse si elle est nécessaire pour supprimer la machine. À son démarrage, le runner supprime les machines qu'il a laissées |
| `READY_COMMAND` | | Exécutée sur la machine jusqu'à ce qu'elle réussisse, par exemple `docker info` |
| `MAX`, `CAPACITY` | `1`, `1` | Nombre de machines, et nombre de jobs en même temps sur chacune |
| `MAX_USE` | `1` | Nombre de jobs avant qu'une machine soit supprimée, `0` pour aucune limite |
| `IDLE`, `IDLE_TIME` | `0`, `300` | Nombre de machines qui attendent les jobs, et secondes avant que les autres soient supprimées |
| `ACQUIRE_TIMEOUT` | `900` | Secondes pour obtenir une machine |
| `REMOVE_ON_SHUTDOWN` | `true` | |

`GITNESS_RUNNER_CONCURRENCY` vaut au plus `MAX` x `CAPACITY`. Avec `docker-autoscaler`, l'utilisateur SSH doit avoir le droit d'utiliser `/var/run/docker.sock`.

```shell
GITNESS_RUNNER_EXECUTOR=docker-autoscaler
GITNESS_RUNNER_INSTANCE_CREATE_COMMAND='my-cloud create "$GITNESS_INSTANCE_NAME" --image docker >&2 && my-cloud ip "$GITNESS_INSTANCE_NAME"'
GITNESS_RUNNER_INSTANCE_REMOVE_COMMAND='my-cloud delete "$GITNESS_INSTANCE_NAME"'
GITNESS_RUNNER_INSTANCE_LIST_COMMAND='my-cloud list --names'
```

### virtualbox et parallels

Votre machine virtuelle a un serveur SSH, git, et l'utilisateur de `GITNESS_RUNNER_SSH_USER`. Un clone est fait pour chaque job simultané, et revient à son premier instantané avant chaque job.

| Variable, après `GITNESS_RUNNER_VM_` | Défaut | |
| --- | --- | --- |
| `BASE_NAME` | | Votre machine |
| `DISABLE_SNAPSHOTS` | `false` | Un nouveau clone pour chaque job |
| `BASE_SNAPSHOT`, `BASE_FOLDER`, `START_TYPE` | l'instantané actuel, , `headless` | virtualbox |
| `TEMPLATE_NAME`, `TIME_SERVER` | `<base>-template`, `time.apple.com` | parallels |

### custom

Les pilotes écrits pour l'exécuteur custom de `gitlab-runner` ont les mêmes arguments, étapes, variables `CUSTOM_ENV_*`, fichiers et codes de sortie.

| Variable, après `GITNESS_RUNNER_CUSTOM_` | Défaut | |
| --- | --- | --- |
| `RUN_EXEC` | | Exécute un script : son chemin, puis le nom de l'étape |
| `CONFIG_EXEC`, `PREPARE_EXEC`, `CLEANUP_EXEC` | | Facultatifs |
| `CONFIG_ARGS`, `PREPARE_ARGS`, `RUN_ARGS`, `CLEANUP_ARGS` | | Des mots, ou une liste JSON |
| `CONFIG_EXEC_TIMEOUT`, `PREPARE_EXEC_TIMEOUT`, `CLEANUP_EXEC_TIMEOUT` | `3600` | Secondes |
| `GRACEFUL_KILL_TIMEOUT` | `600` | Secondes entre les signaux `TERM` et `KILL` quand un job est arrêté |

Les étapes autres que les scripts ont besoin de `gitness-runner` là où elles tournent : sans lui, les jobs n'ont que leurs sources.

## Limites

* Le cache reste sur le runner (pas de stockage objet) et n'est jamais vidé.
* Pas d'étapes `run:`, pas d'inputs de job, pas de terminal web, pas de secrets d'un vault.
* Avec `kubernetes`, un job clone de nouveau à chaque fois, et un service n'est attendu qu'avec `HEALTHCHECK_TCP_PORT`.
* Sous Windows, le runner n'est pas un service par lui-même.

## Garder vos runners GitLab

Un `gitlab-runner` officiel marche avec Gitness sans aucun changement : même enregistrement, même jeton, même adresse. Après [une migration](./migrate-from-gitlab.md), les runners existants continuent d'eux-mêmes. Ceux d'un autre serveur, comme gitlab.com, n'ont besoin que [d'une nouvelle adresse et d'un nouveau jeton](./move-from-gitlab-com.md#3-pair-your-runners-again).

Il n'y a pas de job router : un `gitlab-runner` dont l'option `FF_USE_JOB_ROUTER` est activée en est informé (`501` sur `/runners/router/discovery`), écrit *not configured/enabled* dans son log, et demande ses jobs comme d'habitude. Retirez l'option pour ne plus avoir cette ligne.
