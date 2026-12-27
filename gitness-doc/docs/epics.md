---
title: "Epics and roadmap: plan over several projects"
sidebar_label: "Epics and roadmap"
description: "Group the issues of several projects in epics, follow them on a simple Gantt chart, and close an epic with everything inside, in Gitness, free of charge."
tags:
  - gitness
  - epics
---

# Epics and roadmap

An **epic** is a goal which takes several issues, often in several projects. It belongs to a group, and it can hold other epics. They are in the menu *Plan* of a group.

## The roadmap

*Plan > Roadmap* shows the epics over time, as a simple Gantt chart: a line for each epic, the epics inside under their parent.

![The roadmap of the group Acme, with the progress of each epic](/img/screenshots/en/roadmap.webp)

- The bright part of a bar is what is done: the closed epics and issues, on all those inside.
- A closed epic is green. An epic whose due date is past and which is still open is *Late*.
- An epic without a start or a due date fades out on that side.
- The scale is in weeks, months or quarters.

## Create an epic

In *Plan > Epics*, choose *New epic*. From the page of an epic, *Add* creates an issue or an epic inside it, *Existing issue* and *Existing epic* put one there. An issue also has its epic in its right column.

An issue or an epic has only one parent. There are 7 levels of epics at most, and an epic can't be inside itself.

### Dates

Each date is *Fixed*, or *Inherited* from the children: the first start date and the last due date of the epics and the issues directly inside. An issue without its own date takes the one of its milestone.

## Follow and close the children

![An epic, with its epics and its issues](/img/screenshots/en/epic.webp)

The round button of each child tells where it is, and changes it:

- a red cross: it isn't done. A click closes it;
- a green check: it's done. A click reopens it.

Closing an epic also closes all the epics and the issues which are still open inside, at all levels. Gitness asks first, and tells how many there are.

![The confirmation, before closing an epic with its issues](/img/screenshots/en/epic-close.webp)

:::warning
Reopening the epic doesn't reopen its children: each one has to be reopened on its own.
:::

What you can't change, such as an issue of a project where you have no role, stays open, and Gitness tells you.

## Who can do what

| | Role in the group |
|---|---|
| See the epics | Everyone who sees the group |
| See the confidential ones | Planner |
| Create, change and close | Planner |
| Delete | Owner. The children stay |

An epic only shows the children which you are allowed to see. A confidential epic only takes confidential epics and issues.

## API and command line

The routes are those of GitLab: `/api/v4/groups/:id/epics`, with `/epics` and `/issues` for the children. As in GitLab, `state_event=close` closes the epic alone. To close everything inside too:

```shell
curl -X POST -H "PRIVATE-TOKEN: $TOKEN" https://git.example.com/v1/groups/acme/epics/12/close
```

With the [command line](./cli.md):

```shell
gitness epic ls --group acme --state opened
gitness epic create --group acme --title "Sell in five countries" --due-date 2027-05-26
gitness issue update 4 --project acme/shop --epic-id 31
gitness epic close-all 12 --group acme
```

The [assistant and the MCP server](./ai.md) can use the epics too.
