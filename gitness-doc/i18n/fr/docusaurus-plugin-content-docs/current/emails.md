---
title: "Fournisseur d'e-mails et notifications"
sidebar_label: "E-mails"
description: "Choisissez le fournisseur d'e-mails de votre instance Gitness dans l'administration, et voyez quelles notifications, confirmations et alertes elle envoie."
tags:
  - gitness
  - email
---

# E-mails

Gitness envoie les notifications, les liens qui confirment une adresse ou changent un mot de passe oublié, et les alertes de sécurité des comptes. Rien n'est envoyé tant qu'un administrateur n'a pas configuré de fournisseur : tout est en base de données, il n'y a pas de variable d'environnement.

## Configurer un fournisseur

Dans *Administration > E-mails*, configurez au moins un fournisseur. Le premier de cette liste qui est configuré envoie tous les e-mails :

| Fournisseur | Ce qu'il lui faut |
|---|---|
| CWCloud | Une clé d'API de [CWCloud](https://console.cwcloud.tech), et l'adresse de l'API si ce n'est pas la publique |
| Brevo | Une clé d'API |
| SendGrid | Une clé d'API |
| SMTP | Un serveur, avec STARTTLS (port 587 par défaut), TLS (465) ou rien pour un relais local, et un compte s'il en demande un |

Les clés et les mots de passe sont chiffrés avec `GITNESS_DB_KEY_BASE` et ne sont plus jamais affichés. Laissez le champ vide pour garder celui qui est enregistré. Il faut le retaper quand l'adresse du serveur change. La connexion à CWCloud peut aussi [créer les buckets des projets scion](./scion.md#faire-créer-le-bucket).

Ensuite :

1. Renseignez l'**expéditeur** : une adresse que votre fournisseur accepte. Sans elle, les e-mails viennent de `gitness@<hôte de GITNESS_EXTERNAL_URL>`, que la plupart des fournisseurs refusent.
2. Envoyez un **test** : l'erreur du fournisseur est affichée telle quelle.

Les e-mails attendent dans la base de données. Quand le fournisseur ne répond pas, Gitness réessaie pendant plus d'une demi-heure. Ceux qui ont échoué sont comptés sur la même page, avec un bouton pour les renvoyer, et les [messageries de l'instance](./observability.md#discord-slack-and-other-chats) sont prévenues.

Les mêmes réglages sont dans l'[API](./api.md) : `/v1/mail`, `/v1/mail/providers/{provider}`, `/v1/mail/test` et `/v1/mail/retry`.

## Notifications

Chaque utilisateur choisit un niveau dans *Paramètres utilisateur > Notifications*, et un autre pour un groupe ou un projet avec la cloche de sa page :

| Niveau | E-mails |
|---|---|
| Tout (`watch`) | Toute l'activité |
| Ce à quoi je participe (`participating`), par défaut | Ce qu'il a créé, commenté, relit, ou dont il a la charge |
| Quand je suis mentionné (`mention`) | Seulement quand quelqu'un écrit son `@identifiant` ou lui confie quelque chose |
| Personnalisé (`custom`) | Ce à quoi il participe, et les événements qu'il choisit |
| Rien (`disabled`) | Aucun, sauf pour ce qu'il suit |

- Le résultat d'un pipeline ne va qu'à l'utilisateur qui l'a lancé.
- *Suivre* et *Ne plus suivre*, sur le côté d'un ticket ou d'une merge request, passent avant le niveau. Une mention est quand même envoyée.
- Personne ne reçoit d'e-mail sur ce qu'il ne peut pas voir : tickets confidentiels, notes internes, projets privés.
- Ce que vous faites vous-même ne vous est pas envoyé, sauf si vous le demandez.
- Les e-mails sont dans la langue du lecteur, et ceux d'un même ticket ou d'une même merge request sont regroupés en une conversation.

Après une migration, les niveaux, les abonnements et les adresses de notification de GitLab sont repris tels quels.

## Comptes

- **Mot de passe oublié** : le lien est sur la page de connexion. Il fonctionne une fois, pendant six heures, et ferme les autres sessions. Il n'est pas proposé quand la connexion par mot de passe est coupée.
- **Confirmation de l'adresse** de ceux qui s'inscrivent : aucune, sous trois jours, ou avant la première connexion. C'est le réglage `email_confirmation_setting` de GitLab. Les [rapporteurs externes](sign-in.md#sign-up) confirment toujours la leur avant la première connexion.
- **Nouvel utilisateur** : un administrateur peut envoyer un lien pour choisir le mot de passe, au lieu d'en donner un.
- **Changement d'adresse** : dans *Paramètres utilisateur > Profil*. La nouvelle adresse ne remplace l'ancienne qu'une fois ouvert le lien qui y est envoyé, et l'ancienne est prévenue.
- **Alertes** : nouveau mot de passe, nouvelle clé SSH, nouveau jeton d'accès, nouveau membre d'un projet ou d'un groupe, compte à approuver.
