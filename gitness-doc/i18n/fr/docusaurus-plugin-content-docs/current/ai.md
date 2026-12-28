---
title: "Assistant IA et serveur MCP pour vos projets"
sidebar_label: "Assistant IA et serveur MCP"
description: "Un assistant IA qui demande avant de modifier, un serveur MCP pour votre client IA, des skills pour les agents de code et un agent en ligne de commande."
tags:
  - gitness
  - AI
  - MCP
---

# Assistant IA et serveur MCP

Gitness est fait pour les agents IA autant que pour les humains : un assistant avec son propre jeton temporaire, un serveur MCP, des [skills](./skills.md) que n'importe quel agent de code trouve dans les dépôts, et un [agent en ligne de commande](./cli.md#ia). Tout est open source et marche avec le fournisseur de votre choix.

Les fonctions d'IA de GitLab (Duo) ne sont pas reprises. L'assistant a besoin d'un abonnement que vous apportez. Les skills et le serveur MCP n'en demandent pas.

## Abonnements

Chaque utilisateur ajoute les siens dans *Paramètres utilisateur > Abonnements IA* : OpenAI, Anthropic, Google, Mistral, DeepSeek, OpenRouter, CWCloud, ou une passerelle LiteLLM, avec ou sans jeton OIDC. Le bouton de test pose une question au fournisseur. En cas d'échec, il affiche la commande `curl` équivalente, avec les secrets masqués.

Un abonnement peut être partagé avec un utilisateur ou un groupe entier, sous-groupes compris. Ils l'utilisent sans voir sa clé.

## L'assistant

Il répond à partir de ce que vous pouvez voir dans Gitness, car il appelle l'API avec vos propres droits. Il vous demande avant de modifier quoi que ce soit.

Demandez-lui par exemple « les 10 derniers commits d'Alice », quel que soit le projet, ou « qui est le plus gros contributeur de groupe/projet ? ». Il suit les [skills](./skills.md) du projet, et peut en écrire de nouveaux.

Il a sa page, *Votre travail > Assistant IA*, et un bouton rond en bas de chaque page dès que vous avez un abonnement, le vôtre ou un abonnement partagé. Une conversation commencée là continue dans la page.

### Sa signature {#signature}

Depuis la version 1.14.14, les assistants disent qui ils sont dans ce que les autres lisent. Leurs commentaires, et les descriptions des merge requests, tickets et epics qu'ils ouvrent, finissent par le nom de l'abonnement IA en italique, par exemple *Claude Code*. L'assistant de code fait de même.

Gitness ajoute lui-même cette ligne aux réponses qu'il publie en commentaire. Pour le reste, leurs consignes le demandent. Un client du [serveur MCP](#serveur-mcp) n'a pas d'abonnement : il signe avec le nom de son modèle.

Choisissez un nom d'abonnement que les autres peuvent lire : cela vaut aussi pour un abonnement partagé.

### Son jeton

L'assistant ne reçoit jamais votre session ni votre propre jeton. Pour chaque question, Gitness crée un jeton nommé `ai-agent-` suivi de 6 caractères, et le révoque dès que la réponse est là, même après une erreur ou si vous quittez la page. Le serveur MCP fait de même à chaque appel.

- Il a au plus vos droits : à partir d'un jeton avec le scope `read_api`, il ne peut que lire.
- Il n'atteint ni les secrets (jetons, clés, variables de CI, webhooks) ni git.
- Pendant la réponse, il est dans *Paramètres utilisateur > Jetons d'accès*, avec un badge. Révoquez-le là pour arrêter l'assistant tout de suite.
- Si Gitness s'arrête avant de le révoquer, il expire tout seul après `GITNESS_AI_TOKEN_TTL_MINUTES`.

| Variable | Défaut | |
|---|---|---|
| `GITNESS_AI_TOKEN_TTL_MINUTES` | `120` | Durée de vie du jeton que l'assistant utilise pour une question |
| `GITNESS_AI_CODE_TOKEN_TTL_MINUTES` | `2880` | Durée de vie du jeton donné à un [code harness](#lassistant-de-code) |
| `GITNESS_AI_ALLOW_PRIVATE_NETWORK` | `true` | Permet à un abonnement de viser le réseau local, pour une passerelle, et aussi aux [sources des skills](./skills.md#depuis-dautres-dépôts) |

Une réponse peut prendre plus d'une minute : un reverse proxy placé devant Gitness doit attendre assez longtemps.

## L'assistant de code

Depuis la version 1.14.3, un agent de code peut travailler sur vos dépôts depuis le chat : il modifie le code, commite sur une branche, ouvre la merge request, et la fusionne si vous le demandez.

Gitness n'exécute pas cet agent. Il est de l'autre côté d'un abonnement, par exemple derrière un external adapter de CWCloud qui lance Claude Code ou OpenCode. Pour le dire, activez *Code harness* dans l'abonnement.

![L'assistant de code sur la page d'un projet, après l'ouverture d'une merge request](/img/screenshots/fr/code-assistant.webp)

Le bouton rond devient alors l'*Assistant de code* dans les pages d'un projet, avec une conversation par projet. Partout ailleurs, et sans un tel abonnement, c'est l'assistant habituel qui répond.

### Obtenir un agent {#get-an-agent}

Vous n'avez pas à installer l'agent vous-même : [contactez CWCloud](./contact.mdx) pour faire déployer **Claude Code** ou **OpenCode**, sous forme d'external adapter de l'API IA de CWCloud. Il fonctionne avec votre propre clé API, celle d'Anthropic pour Claude Code ou celle d'OpenCode pour OpenCode : l'usage est facturé directement sur votre compte, selon les conditions de ce fournisseur.

Vous ajoutez ensuite CWCloud comme abonnement dans Gitness, avec cet adapter comme modèle, et vous activez *Code harness*.

### Sa façon de travailler par défaut

Chaque changement va sur une nouvelle branche, avec des [commits sémantiques](https://www.conventionalcommits.org/fr) comme `feat(cart): add a discount`, et se termine par une merge request vers la branche par défaut. Les [skills](./skills.md) du dépôt passent avant : écrivez-y une autre façon de nommer les branches, une autre cible, ou qu'il ne faut pas de merge request.

L'agent écrit comment il a testé dans un commentaire de la merge request : ce qu'il a lancé, les résultats, et ce qu'il n'a pas pu lancer. Quand vous l'appelez depuis [un ticket](#depuis-les-commentaires-dun-ticket), sa réponse les donne aussi à cet endroit. Une skill du dépôt peut demander de ne pas commenter la merge request.

### Ce que l'agent reçoit

À chaque question, Gitness lui donne :

- le projet, sa branche par défaut, la page que vous regardez, et la conversation ;
- comment travailler avec ce type de dépôt : [git](./git.md) ou [scion](./scion.md) ;
- les [skills](./skills.md) à suivre : où sont ceux du dépôt, et le texte de ceux de ses groupes et des [autres sources de son `pollen.yaml`](./skills.md#depuis-dautres-dépôts), même s'ils n'ont jamais été installés. Il faut être au moins *Reporter* du projet pour qu'ils soient transmis ;
- un jeton temporaire, pour cloner, pousser et appeler l'API.

L'agent fait le reste de son côté, et ne demande pas avant chaque modification comme l'assistant habituel : il fait ce que vous avez demandé. Ses consignes lui interdisent de pousser sur la branche par défaut ou de fusionner sans votre demande, mais seuls vos droits l'en empêchent vraiment : il peut pousser sur toutes les branches où vous le pouvez.

### Le jeton de l'agent

Il est nommé `ai-agent-code-` suivi de 6 caractères, ou `ai-agent-code-ci-` pour un [pipeline en échec](#ai-pipeline-fix). Il est valable 48 heures, car le travail peut continuer après la réponse. L'agent le révoque lui-même quand il a terminé, avec `DELETE /api/v4/personal_access_tokens/self` : ses consignes le lui demandent.

- Il a vos droits, sur tous vos projets, sauf pour [`!ai-spec`](#depuis-les-commentaires-dun-ticket) où il ne peut que lire : n'activez *Code harness* que pour un service de confiance.
- Contrairement à celui de l'assistant habituel, il ouvre git et scion. Il n'atteint pas non plus les autres secrets.
- Gitness ne le révoque pas, même après une erreur, ou si vous appuyez sur *Arrêter* ou quittez la page. Un agent qui l'oublie le laisse valable jusqu'à sa fin : `GITNESS_AI_CODE_TOKEN_TTL_MINUTES` change les 48 heures.
- Pour y mettre fin vous-même, et arrêter l'agent : *Paramètres utilisateur > Jetons d'accès*. Chacun indique son projet, ou le commentaire dont il vient.
- Un harness partagé par quelqu'un d'autre n'est jamais choisi par défaut, et Gitness vous demande votre accord avant la première question.

### Les longues réponses

Gitness attend l'agent pendant 2 heures au maximum. Entre-temps, il envoie un signe de vie à votre navigateur toutes les 15 secondes, pour qu'un reverse proxy ne coupe pas la connexion. La passerelle entre Gitness et l'agent doit attendre aussi longtemps : un external adapter de CWCloud a son propre *timeout*, de 30 secondes par défaut, à augmenter là-bas.

Avec l'API, `POST /v1/ai/chat` prend `code: true` et `project`, et `stream: true` pour recevoir la réponse en server-sent events.

## Depuis les commentaires d'un ticket ou d'une merge request {#depuis-les-commentaires-dun-ticket}

Une ligne qui commence par une de ces commandes appelle un assistant, et la suite est son prompt. Cela marche dans les tickets depuis la version 1.14.4, et dans les merge requests depuis la version 1.14.10 :

| Commentaire | Qui répond |
|---|---|
| `!ai-ask <prompt>` | L'[assistant](#lassistant) habituel |
| `!ai-spec <prompt>` | L'[assistant de code](#lassistant-de-code), avec un plan à valider. Il ne modifie rien |
| `!ai-code <prompt>` | L'assistant de code, qui fait le travail et ouvre la merge request, ou commite sur celle où vous écrivez |

![Un plan demandé avec !ai-spec, puis le travail avec !ai-code](/img/screenshots/fr/ai-ticket.webp)

Il met 👀 sur le commentaire quand il commence, et répond dans son fil sous le nom *AI assistant*. Vous pouvez quitter la page. Depuis la version 1.14.16, quand `!ai-code` a fait un commit, l'agent termine par un commentaire dans le fil : *J'ai terminé, voici le commit :* et son sha, dans la langue de votre prompt. Il l'écrit avec votre compte, même quand le travail continue après sa réponse. Sans prompt, c'est la description du ticket qui sert de prompt, ou son titre s'il n'a pas de description.

Pour continuer, écrivez une autre commande dans le même ticket ou la même merge request : l'assistant se souvient de ce que vous vous y êtes dit. `!ai-code je valide` lance le plan du dernier `!ai-spec`, et `!ai-ask oui` accepte une modification proposée par l'assistant habituel, pendant 24 heures.

- **Qui peut les appeler ?** Les [developers](#who-calls-an-agent) du projet et au-dessus.
- **Quel abonnement, quels droits ?** Ceux de la personne qui écrit la commande, même quand elle modifie le texte de quelqu'un d'autre. Quelqu'un sans abonnement reçoit une réponse qui explique comment en ajouter un, et n'utilise jamais le vôtre.
- **Un harness partagé** doit d'abord être accepté : posez une question à l'assistant de code dans les pages d'un projet.
- **Le plan ne fait que lire** : le jeton de `!ai-spec` peut cloner, mais ni pousser ni modifier quoi que ce soit.
- **Qui lit la réponse ?** Tous ceux qui lisent le ticket ou la merge request. Un commentaire interne reçoit une réponse interne. L'assistant ne voit les commentaires internes que dans ce cas.
- **Relisez la page avant `!ai-code`** : l'agent reçoit la description et les 50 derniers commentaires, écrits par d'autres. Il a pour consigne de n'obéir qu'à vous, mais aucun modèle n'est à l'abri d'un piège.
- Une commande dans une citation ou dans un bloc de code n'appelle personne. Les assistants eux-mêmes et les jobs de CI non plus.

Ces commandes marchent aussi avec l'API. Si Gitness s'arrête pendant le travail, il le dit en commentaire au lieu de recommencer.

### Quand vous modifiez un commentaire ou la description {#ai-on-change}

Depuis la version 1.14.19, une commande marche aussi quand vous l'ajoutez à un commentaire, ou à la description d'un ticket ou d'une merge request, en les modifiant. Pour une description, les 👀 sont sur le ticket ou la merge request, et la réponse est un nouveau commentaire.

- **Modifiez la commande ou son prompt** pour rappeler l'assistant. Un premier appel encore en cours n'est pas arrêté.
- **Le reste n'appelle personne** : une modification avant la commande, ou une case cochée.
- **Dans un texte écrit par quelqu'un d'autre**, la ligne de la commande doit être nouvelle : corriger son texte ne lance jamais sa commande avec votre abonnement.
- **Sans prompt**, c'est le reste de la description qui sert de prompt.
- **À la création** d'un ticket ou d'une merge request, une commande dans la description n'appelle personne.

### Sur une merge request

`!ai-code` commite sur la branche de la merge request, et n'en ouvre pas d'autre. L'*Assistant de code* du bouton rond fait de même quand vous l'appelez depuis la page d'une merge request.

![Une remarque sur une ligne, puis !ai-code en dessous](/img/screenshots/fr/ai-merge-request.webp)

- **Sous une remarque**, la commande n'a pas besoin de prompt : le premier commentaire du fil en tient lieu. L'agent connaît le fichier et la ligne, et répond à cet endroit.
- **Sur un projet [scion](./scion.md)**, une merge request ouverte avec `gitness scion mr` reçoit une nouvelle révision de son changement. Les autres reçoivent un commit de plus.
- **Depuis un fork**, l'agent pousse sur le fork : il vous faut le droit d'y pousser.
- **Fermée ou fusionnée**, sa branche ne mène plus nulle part : l'agent doit le dire, et utiliser une nouvelle branche.
- **Quand sa branche est celle par défaut**, par exemple de `main` vers `production`, l'agent doit vous demander avant d'y commiter.

## Faire développer les tickets par un agent {#ai-auto-dev}

Depuis la version 1.14.17, l'[assistant de code](#lassistant-de-code) peut travailler de lui-même sur les tickets. Un propriétaire active *AI auto dev*, dans *Paramètres > Général* d'un projet ou d'un groupe. Les sous-groupes et les projets suivent le réglage du groupe le plus proche, sauf s'ils ont le leur.

L'agent prend les **tickets ouverts qui ont le label `todo`**, en moins d'une demi-minute, et y met 👀. Le titre et la description lui servent de prompt, et il lit aussi les commentaires.

- **Il a une merge request à proposer** : il l'ouvre vers la branche par défaut. Gitness remplace le label `todo` par `doing`, et crée ce label s'il n'existe pas. L'agent ne fusionne jamais.
- **Il a des questions** : il les pose en commentaire, et le label reste `todo`. Répondez par un commentaire qui commence par [`!ai-code`](#depuis-les-commentaires-dun-ticket) : le label change avec la merge request qui suit. Cette réponse utilise votre propre abonnement.
- **Il n'y a rien à changer dans le code** : il explique pourquoi en commentaire.

:::warning

Les tickets qui ont déjà le label quand vous activez l'option sont pris aussi. Regardez-les d'abord : chacun consomme votre abonnement.

L'agent travaille avec les droits du propriétaire qui l'a activé, et ne demande rien avant de commencer. Lisez un ticket écrit par quelqu'un d'autre avant d'y mettre le label : l'agent a pour consigne qu'un ticket ne donne aucun autre droit, mais aucun modèle n'est à l'abri d'un piège.

:::

- **Pour recommencer**, enlevez le label et remettez-le.
- **Quand le propriétaire ou son abonnement ne convient plus**, la page des réglages le dit, et les tickets attendent.
- `Todo` et `TODO` marchent aussi.
- Un commentaire interne n'est pas donné à l'agent, dont la réponse est visible par tous.

Avec l'API : `GET`, `PUT` `{"enabled": true}` et `DELETE` sur `/v1/projects/:id/ai_auto_dev`, et de même pour `/v1/groups/:id`.

### Qui peut appeler un agent ? {#who-calls-an-agent}

Les **developers** du projet et au-dessus. Depuis la version 1.14.17, les autres, rapporteurs externes ou membres avec le rôle *Reporter*, *Planner* ou *Guest*, créent des tickets et commentent, mais :

- leurs `!ai-ask`, `!ai-spec` et `!ai-code` sont de simples commentaires : personne n'y répond ;
- ils ne peuvent ni poser, ni enlever, ni créer un label. L'API ignore les labels qu'ils envoient, comme GitLab pour ceux qui n'en ont pas le droit.

## Quand un pipeline échoue {#ai-pipeline-fix}

Depuis la version 1.14.13, l'[assistant de code](#lassistant-de-code) peut regarder de lui-même les pipelines en échec. Un propriétaire active *AI pipeline fix*, dans *Paramètres > CI/CD* d'un projet ou d'un groupe. Les sous-groupes et les projets suivent le réglage du groupe le plus proche, sauf s'ils ont le leur.

![Un pipeline en échec, avec la cause et la merge request de l'assistant de code](/img/screenshots/fr/ai-pipeline-fix.webp)

L'agent reçoit la fin des logs des jobs en échec, le nom de leurs runners et les [skills](./skills.md) du projet. Selon la cause :

- **L'erreur est dans le dépôt** : il ouvre une merge request vers la branche en échec. Il ne la fusionne pas.
- **La machine a un problème**, par exemple un disque plein : il cherche parmi ses outils MCP celui qui fait la réparation, le lance une fois, puis relance le pipeline.
- **L'échec vient de l'extérieur et ne dure pas**, par exemple un délai réseau dépassé : il relance le pipeline.
- **Rien de tout cela ne le corrige** : depuis la version 1.14.14, il ouvre un ticket dans le projet, dans la langue du propriétaire. On y trouve ce que l'agent a observé, ce qu'il a vérifié, les causes probables et ce qui reste à faire. Si un ticket ouvert a déjà la même cause, il y ajoute un commentaire à la place.

Sa réponse est sur la page du pipeline, pour les membres du projet, et dans un commentaire de la merge request ouverte de la branche quand il y en a une.

### Quel abonnement, quels droits ?

Ceux du propriétaire qui l'a activé, quelle que soit la personne qui a lancé le pipeline. Il lui faut un abonnement avec *Code harness* activé. S'il perd le rôle, son compte ou cet abonnement, la page des réglages le dit, et un autre propriétaire doit réactiver l'option.

:::warning

L'agent ne demande rien avant d'agir, et son [jeton](#le-jeton-de-lagent) a tous les droits de ce propriétaire. Ceux qui peuvent lancer un job peuvent écrire ce qu'ils veulent dans son log. L'agent a pour consigne de ne jamais prendre un log pour un ordre, mais aucun modèle n'est à l'abri d'un piège : n'activez l'option que pour des projets dont les développeurs ont votre confiance.

Les logs partent chez le fournisseur de l'abonnement. Gitness y cache les variables *masquées*, pas les secrets qu'un script affiche autrement.

:::

### Réparer une machine {#repair-a-machine}

Les serveurs MCP sont ceux de l'agent, pas de Gitness. Avec un code harness de CWCloud, ce sont les serveurs MCP de votre compte CWCloud.

[cmd-api](https://gitness.cwcloud.tech/oss/cmd-api), par exemple, fait un outil MCP à partir d'une commande d'une machine. Pour nettoyer le disque d'un runner :

1. Lancez une instance de cmd-api sur la machine du runner, avec `API_CMD=docker system prune -af`, une clef `CMD_API_KEY`, et le socket Docker de la machine.
2. Dans `CMD_API_DESCRIPTION`, écrivez ce qu'elle fait et pour quelle machine : `Libère le disque du runner builder-1 : supprime les images et les caches Docker inutilisés`.
3. Ajoutez son adresse, `https://cmd-api.example.com/v1/ai/mcp`, aux serveurs MCP de votre compte CWCloud.

L'agent compare cette description avec l'erreur et avec la description du runner. Il a pour consigne de ne lancer un outil que s'il fait clairement cette réparation, pour cette machine, et ne supprime que ce qui peut être refait.

### Ses limites

- Un commit n'est regardé qu'une fois en 12 heures, même si son pipeline est relancé ou s'il en a plusieurs.
- Les pipelines des branches que l'agent a poussées ne sont pas regardés, tant que personne d'autre n'y pousse : cela ne finirait jamais.
- Un job avec `allow_failure`, ou un pipeline annulé, n'appelle personne. Un `.gitness-ci.yml` incorrect, si.
- Si un pipeline relancé par l'agent échoue encore, il n'est pas regardé une seconde fois : la réponse sur sa page dit qu'il a été relancé.
- Dans un projet sans tickets, les détails sont dans la réponse sur la page du pipeline.
- Le pipeline d'un fork suit le réglage du fork.
- Une skill du projet peut changer la façon de travailler de l'agent, par exemple le nom des branches.

Avec l'API : `GET`, `PUT` `{"enabled": true}` et `DELETE` sur `/v1/projects/:id/ai_pipeline_fix`, et pareil pour `/v1/groups/:id`.

## Serveur MCP

`/v1/ai/mcp` permet à n'importe quel client d'IA d'utiliser Gitness, avec un jeton d'accès personnel :

```json
{
  "mcpServers": {
    "gitness": {
      "type": "http",
      "url": "https://git.example.com/v1/ai/mcp",
      "headers": { "Authorization": "Bearer <jeton d'accès personnel>" }
    }
  }
}
```

Il a deux outils : `gitness_api` appelle n'importe quelle route de l'API, et `gitness_skill` lit les guides écrits pour les modèles d'IA, et les [skills](./skills.md) d'un projet ou d'un groupe. Un administrateur en a un troisième, `gitness_appearance`, pour changer le [thème, les logos et le CSS](./appearance.md#avec-une-ia) de l'instance. Un jeton avec la portée `read_api` ne peut que lire.

Sans aucune configuration, *Prompt IA* dans l'interface donne le début d'un prompt à coller dans n'importe quel chat, avec un jeton qui s'arrête au bout de 24 heures.

La [ligne de commande](./cli.md) a aussi son propre serveur MCP, et un agent.

## Depuis CWCloud

`POST /v1/ai/adapter` est l'adaptateur externe de CWAI, dans CWCloud. Déclarez-y l'adresse `https://git.example.com/v1/ai/adapter`, avec un jeton d'accès personnel.
