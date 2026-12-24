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

### Son jeton

L'assistant ne reçoit jamais votre session ni votre propre jeton. Pour chaque question, Gitness crée un jeton nommé `ai-agent-` suivi de 6 caractères, et le révoque dès que la réponse est là, même après une erreur ou si vous quittez la page. Le serveur MCP fait de même à chaque appel.

- Il a au plus vos droits : à partir d'un jeton avec le scope `read_api`, il ne peut que lire.
- Il n'atteint ni les secrets (jetons, clés, variables de CI, webhooks) ni git.
- Pendant la réponse, il est dans *Paramètres utilisateur > Jetons d'accès*, avec un badge. Révoquez-le là pour arrêter l'assistant tout de suite.
- Si Gitness s'arrête avant de le révoquer, il expire tout seul après `GITNESS_AI_TOKEN_TTL_MINUTES`.

| Variable | Défaut | |
|---|---|---|
| `GITNESS_AI_TOKEN_TTL_MINUTES` | `120` | Durée de vie du jeton que l'assistant utilise pour une question |
| `GITNESS_AI_ALLOW_PRIVATE_NETWORK` | `true` | Permet à un abonnement de viser le réseau local, pour une passerelle, et aussi aux [sources des skills](./skills.md#depuis-dautres-dépôts) |

Une réponse peut prendre plus d'une minute : un reverse proxy placé devant Gitness doit attendre assez longtemps.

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
