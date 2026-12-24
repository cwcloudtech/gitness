---
tags:
  - gitness
  - GitLab
---

# Différences avec GitLab

Gitness connaît la base de données de GitLab Community Edition **19.x**. Ce qu'il ne fait pas encore reste dans la base et sur le disque : rien n'est supprimé.

## Pas disponible

| | |
|---|---|
| Registre de conteneurs | Utilisez-en un autre, et donnez son adresse dans `GITNESS_REGISTRY` |
| Registre de paquets (npm, Maven, Docker…) | |
| GitLab Pages | |
| Stockage objet pour le cache du runner | Il reste sur le runner |
| SAML, LDAP, clés WebAuthn | [Google, GitHub, Keycloak ou n'importe quel serveur OpenID Connect](./sign-in.md) |
| « Se connecter avec GitLab » pour d'autres applications (fournisseur OAuth) | Les `id_tokens` des jobs marchent |
| API GraphQL | |
| États Terraform, agents Kubernetes, feature flags, suivi d'erreurs | |
| Service desk, e-mails entrants | |
| Import de projets depuis GitHub, Bitbucket et d'autres | [GitLab et Gitness](./synchronize.md) se copient |
| Verrous de fichiers de Git LFS | LFS lui-même marche |
| Fonctions des éditions payantes (epics, règles d'approbation, tableaux de bord de sécurité…) | |
| Duo et les autres fonctions d'IA | Gitness a [les siennes](#plus-que-gitlab-ce-pour-les-agents-ia) |

## Différent

- **Les e-mails** se configurent dans l'administration, pas dans un fichier : CWCloud, Brevo, SendGrid ou SMTP. Les réglages de `gitlab.rb` sont à retaper. Voir [E-mails](./emails.md). On ne peut pas répondre par e-mail, et il n'y a ni résumé d'un push ni signature S/MIME.
- **Langues** : l'interface est en anglais, français, espagnol, italien, allemand, arabe, mandarin et russe. Elle suit le navigateur tant que l'utilisateur n'en choisit pas une.
- **Thèmes** : les modes, les six thèmes et les sept colorations du code sont ceux de GitLab, et les utilisateurs gardent ceux qu'ils avaient. Le thème donne aussi sa couleur aux boutons, orange par défaut. Les utilisateurs ne règlent ni les couleurs des diffs ni la largeur des pages. Un administrateur choisit aussi le [thème par défaut, les logos et un CSS](./appearance.md) pour toute l'instance. De la page *Apparence* de GitLab, le titre, les logos et l'icône sont repris ; les textes de la page de connexion, les messages d'en-tête et de pied de page et les réglages PWA ne le sont pas.
- **Modifier un fichier** : *Modifier* ouvre Monaco, avec la coloration de l'extension du fichier. Le changement est commité directement, ou ouvre une merge request depuis une branche temporaire, supprimée une fois mergée. Il n'y a pas de Web IDE.
- **Les jetons d'accès** peuvent vivre sans date d'expiration.
- **Les tâches de fond** sont dans PostgreSQL. Il n'y a ni Redis, ni Sidekiq, ni Gitaly.
- **Stockage objet** : un [stockage S3](./configuration.md#stockage-objet) pour les fichiers envoyés, les objets LFS, les artefacts, les journaux et les sauvegardes. Les fichiers passent toujours par l'API, jamais par une adresse du bucket. Les dépôts git restent sur le disque, comme dans GitLab.
- **La configuration** est dans des variables d'environnement. Les réglages de `/etc/gitlab/gitlab.rb` ne sont pas lus, ceux de l'administration le sont.

## Plus que GitLab CE pour les agents IA

L'assistant de GitLab, ses agents et les skills qu'ils lisent demandent une édition payante (Premium ou Ultimate). La Community Edition a un serveur MCP, depuis la 19.2. Gitness a tout ceci sous licence MIT :

- un [assistant](./ai.md#lassistant) dans l'interface, avec le fournisseur de votre choix et votre propre abonnement, qui demande avant de modifier quoi que ce soit ;
- un [jeton](./ai.md#son-jeton) créé pour chaque question, avec au plus vos droits, révoqué avec la réponse ;
- un [serveur MCP](./ai.md#serveur-mcp) pour votre propre client IA, qui prend un jeton d'accès personnel ;
- des [skills](./skills.md) dans les dépôts, que tous les agents de code trouvent, et que les groupes donnent à leurs nouveaux projets ;
- un [agent et un serveur MCP en ligne de commande](./cli.md#ia).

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
