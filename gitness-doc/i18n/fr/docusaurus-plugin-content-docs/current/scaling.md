---
title: "Passer à l'échelle : plusieurs instances de l'API"
sidebar_label: "Lancer plusieurs instances de l'API"
description: "Lancez plusieurs instances de l'API de Gitness derrière un répartiteur de charge, avec PostgreSQL et un dossier partagé ou un stockage objet S3, sans Redis."
tags:
  - gitness
---

# Lancer plusieurs instances de l'API

Vous pouvez démarrer autant d'instances de `gitness-api` que vous voulez derrière un répartiteur de charge. Elles ne partagent que la base et le dossier des données, ou un stockage objet à sa place. Il n'y a pas de Redis ni d'autre file d'attente.

| Ce qui est partagé | Où |
|---|---|
| Sessions | `gitness_sessions` |
| Tâches de fond (webhooks, suppressions, ce qui suit un push) | `gitness_jobs` |
| Tâches périodiques, lancées par une instance à la fois | `gitness_schedules` |
| Verrous (deux fusions dans la même branche, par exemple) | `gitness_locks` |
| Dépôts des projets git | le dossier monté |
| Dépôts des projets scion | le dossier monté, ou un [bucket](./scion.md#le-stockage-dans-un-bucket) |
| Artefacts, journaux de jobs, fichiers joints, LFS | le dossier monté, ou un [stockage objet](./configuration.md#stockage-objet) |

Quand une instance s'arrête, elle termine les tâches qu'elle a commencées, et les autres prennent le reste. Quand elle meurt, ses tâches sont reprises par une autre au bout de deux minutes au plus. Une tâche peut alors passer deux fois : un webhook peut être reçu une seconde fois.

Une tâche qui échoue est retentée, avec un délai de plus en plus long, puis reste sept jours dans `gitness_jobs` avec son erreur :

```sql
SELECT kind, last_error, failed_at FROM gitness_jobs WHERE failed_at IS NOT NULL ORDER BY failed_at DESC;
```

## Sans dossier partagé

Les instances ne partagent aucun dossier quand tout ceci est vrai :

1. tous les projets sont des [projets scion, dans un bucket](./scion.md#le-stockage-dans-un-bucket) ;
2. les fichiers joints, les objets LFS, les artefacts et les journaux sont dans un [stockage objet](./configuration.md#stockage-objet) ;
3. `GITNESS_SSH_HOST_KEY_DIR` donne les mêmes clés d'hôte à toutes.

Elles sont alors stateless : chacune n'a besoin que d'un disque local vide, et vous pouvez en ajouter ou en retirer selon la charge. Avec la version 1.12.5, nous avons testé deux instances avec chacune son disque, sur un seul ordinateur, qui envoyaient des changements sur la même branche, et tué l'une d'elles pendant ce temps : les deux avaient le même historique, et aucun changement arrivé n'était perdu.

## Le dossier des données

Avec des projets git, ou des projets scion sur le disque, toutes les instances doivent voir le même dossier, monté en lecture et en écriture. Sur une machine, c'est le même volume. Sur plusieurs machines, il faut un système de fichiers réseau comme NFS, et git y est plus lent. Un stockage objet en retire les autres fichiers, mais pas les dépôts git. Plusieurs instances sur des machines différentes n'ont pas encore été testées.

## Les clés d'hôte SSH

La première instance crée les clés d'hôte SSH dans le dossier partagé, et les autres les y lisent. Avec `GITNESS_SSH_HOST_KEY_DIR`, donnez les mêmes clés à toutes.
