---
title: "Themes, logos and custom CSS"
sidebar_label: "Appearance"
description: "Give your Gitness instance your own colors, logo, name and CSS from the admin area, by hand, through the API or with the help of an AI."
tags:
  - gitness
  - appearance
---

# Appearance

*Admin area > Appearance* gives the instance your colors, your logo and your name.

## What wins

1. The custom CSS, over everything else.
2. The theme which the user chose in *Preferences*.
3. The default theme of the instance, for the visitors and for who chose nothing.

In their preferences, *Use the look of the instance* takes a user back to the default theme.

## Default theme

The color mode (light, dark, or the one of the system), one of the six themes, and the colors of the code in light and in dark mode.

A user who had another theme than the default one in GitLab keeps it: it counts as their choice.

## Logos and name

| | Where |
|---|---|
| Top bar | On every page, 28 pixels high |
| Sign-in page | 240 pixels wide at most |
| Icon of the tab | In the browser |
| Name beside the logo | In the top bar, and in the title of the tabs |

PNG, JPEG, GIF, WebP, ICO or SVG, 1 MiB at most. A WebP picture is saved as PNG, which opens everywhere. With only one of the first two logos, it is used in both places. After a [migration from GitLab](./migrate-from-gitlab.md), the title and the logos of its *Appearance* page are taken over.

## Logo of a project or a group {#projects}

*Settings > General* of a project, for its maintainers, or of a group, for its owners: *Choose a file* sends a logo or replaces the current one, and *Remove* brings back the first letter of the name. It is shown in the lists, the menu and at the top of the pages.

PNG, JPEG, GIF, BMP, ICO or WebP, 200 KiB at most, and 192 × 192 pixels is the best size. A WebP picture is saved as PNG, reduced to 512 pixels when it is larger. The logo of a private project is only for those who see the project.

```shell
curl --request PUT --header "PRIVATE-TOKEN: <token>" --form "avatar=@logo.png" "https://gitness.example.com/api/v4/projects/42"
gitness group update my-group --logo logo.png
```

An empty value removes it: `--form "avatar="`, or `--logo ""`.

## Custom CSS

The editor colors the CSS, and *Preview* shows it on your page only, before you save it. A CSS with an unclosed brace, quote or comment is refused, with its line.

Change the variables rather than the classes: a few lines are enough for the whole interface.

```css
/* Colors of Acme */
:root { --accent: #0f766e; --accent-hover: #0b5f59; --on-accent: #fff; --accent-text: #0b5f59; --nav: #e8f3f2; }
[data-theme="dark"] { --accent-hover: #14918a; --accent-text: #5eead4; --nav: #0b1f1e; }
```

| Variable | |
|---|---|
| `--accent`, `--accent-hover`, `--on-accent` | The buttons: background, on hover, text |
| `--accent-text` | The accent used as a text |
| `--nav` | The top bar and the side menu |
| `--panel`, `--soft`, `--raised` | The page, the headers of the blocks, the menus |
| `--text`, `--muted`, `--link`, `--line` | The texts, the links, the lines |

Set the dark mode apart, with `[data-theme="dark"]`: a light `--nav` makes the texts of the dark mode unreadable. `@import` and the fonts of another site are blocked.

If a CSS hides the interface, remove it with the [command line](./cli.md):

```shell
gitness admin appearance update --custom-css ""
```

## Search engines

By default, an instance asks the search engines not to index it: its pages say `noindex`, and it has no sitemap. For an instance whose public projects have to be found, switch off *Ask the search engines not to index this instance*. Then:

- the home page, *Explore*, and the public groups and projects can be indexed, with their description and their README
- `/sitemap.xml` lists them, without the forks, and `/robots.txt` gives its address

The private and the internal projects never appear there, whatever the setting.

`GITNESS_NOINDEX` gives the value to use until an administrator chooses one. With the command line:

```shell
gitness admin appearance update --noindex=false
```

## With an AI

The [assistant](./ai.md), and any client of the MCP server, can do it for an administrator: “give the instance the colors of this site, with this SVG as a logo”. They have a tool, `gitness_appearance`, and a guide, the `appearance` skill, with the variables, the classes and the rules to keep the interface readable. The assistant asks before each change.

## API

`GET` and `PUT /v1/appearance`: only what is sent is changed, and an empty value goes back to Gitness's own.

```shell
curl --request PUT --header "PRIVATE-TOKEN: <token>" \
  --form "theme=blue" --form "header_logo=@logo.svg" \
  "https://gitness.example.com/v1/appearance"
```

GitLab's route, `/api/v4/application/appearance`, works for the title, the description and the logos.
