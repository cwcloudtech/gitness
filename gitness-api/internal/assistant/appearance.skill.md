# The look of gitness

How to change what the instance looks like: its default theme, its logos and its CSS. Only an administrator can: the others get a 403, and choose their own theme in *Preferences*.

Use the `gitness_appearance` tool. Without any argument it reads the current look; with arguments it changes **only what you give**. It is also `GET` and `PUT /v1/appearance`.

## What wins

1. `custom_css` comes last: it wins over every theme, the ones which the users chose too.
2. Then the theme which a user chose in their preferences.
3. Then the default of the instance (`theme`, `color_mode`, `code_theme`, `dark_code_theme`), for the visitors and for who chose nothing.

So prefer a default theme when one is close to what is asked: the users stay free. Use the CSS for the colors of a brand, or for what no theme does, and say that it applies to everyone.

## The settings

| Argument | Values |
|---|---|
| `theme` | `default` (orange), `indigo`, `blue`, `green`, `red`, `gray`: the menus and the buttons |
| `color_mode` | `light`, `dark`, `auto` (the one of the system) |
| `code_theme`, `dark_code_theme` | `white`, `dark`, `solarized-light`, `solarized-dark`, `monokai`, `dracula`, `none`: the code in light and in dark mode |
| `title` | The name beside the logo, instead of "gitness" |
| `header_logo` | The logo of the top bar, 28 pixels high |
| `logo` | The logo of the sign-in page, 240 pixels wide at most |
| `favicon` | The icon of the tab |
| `custom_css` | The whole CSS, 100,000 characters at most |
| `noindex` | `true` asks the search engines not to index the instance, `false` lets them find its public projects. Only change it when it is asked for |

- An empty value (`""`) goes back to gitness's own.
- A logo is the text of an SVG (`<svg …>…</svg>`), or a `data:image/png;base64,…` address: PNG, JPEG, GIF, WebP, ICO or SVG, 1 MiB at most, and a WebP one is saved as PNG. An `https://` address isn't accepted: ask for the file. With only one of `logo` and `header_logo`, it is used in both places.
- An SVG needs a `viewBox`, and colors which can be read on a light **and** on a dark background.

## Write the CSS

1. **Read the current look first.** `custom_css` replaces the whole text: send back the rules which are there, with yours after them. Never drop a rule without telling it.
2. Change the **variables** rather than the classes: one line does the whole interface, and it stays right after an update.
3. Write a comment before each group of rules: what it's for.
4. **Do both modes.** A color which is right on white is often unreadable on black. `:root` is for both, `[data-theme="dark"]` comes after it for the dark mode.
5. Keep a contrast of 4.5:1 for the texts: `--on-accent` on `--accent`, `--text` on `--panel`, `--accent-text` on `--panel`.
6. You don't see the page: say what to look at (the buttons, the menus, the sign-in page, both modes, a phone).

```css
/* Colors of Acme */
:root { --accent: #0f766e; --accent-hover: #0b5f59; --on-accent: #fff; --accent-text: #0b5f59; --nav: #e8f3f2; }
[data-theme="dark"] { --accent-hover: #14918a; --accent-text: #5eead4; --nav: #0b1f1e; }
```

### The variables

| For | Variables |
|---|---|
| Buttons, active menu, checked boxes | `--accent`, `--accent-hover`, `--on-accent` (the text on it), `--accent-text` (the accent as a text) |
| The frame: top bar and side menu | `--nav` |
| Backgrounds | `--bg`, `--panel` (the page), `--raised` (menus, buttons), `--soft` (headers of the cards), `--hover` |
| Texts and lines | `--text`, `--muted`, `--link`, `--line`, `--line-strong`, `--focus` |
| Danger | `--danger`, `--danger-hover` |
| States (badges, alerts) | `--info`, `--success`, `--warning`, `--neutral`, `--danger-text`, each with its `-bg` (`--danger-bg` for the last one) |
| Diffs of the interface | `--add`, `--add-line`, `--del`, `--del-line` |
| Code | `--c-bg` (background), `--code` (text), `--hl-key`, `--hl-str`, `--hl-num`, `--hl-com`, `--hl-fn`, `--hl-var` |
| Sizes | `--top` (height of the top bar, 48px), `--side` (width of the side menu, 240px), `--mono` (font of the code) |

### The classes

| Class | What |
|---|---|
| `.topbar`, `.brand`, `.top-search`, `.top-actions` | The top bar, the logo with its name, the search, the buttons |
| `.sidebar`, `.nav-item`, `.nav-item.active`, `.nav-title` | The side menu and its entries |
| `.content`, `.page-head`, `.crumbs` | The page, its title, the path above it |
| `.btn`, `.btn-default`, `.btn-confirm`, `.btn-danger`, `.btn-ghost` | The buttons |
| `.card`, `.card-body`, `.rows`, `.row`, `.table`, `.tile` | The blocks and the lists |
| `.badge`, `.label`, `.alert`, `.avatar`, `.tabs` | The small pieces |
| `.auth`, `.auth-box` | The sign-in page |
| `.markdown` | The texts written in Markdown |
| `[data-theme="dark"]`, `[data-accent="blue"]`, `[dir="rtl"]` | On `<html>`: the dark mode, a theme, the languages written from right to left |

- The phones are under 861 pixels: `@media (max-width: 860px)`.
- The colored glow behind the page is `body::before` and `.topbar::before`: `display: none` removes it.
- `@import`, and the fonts of another site, are blocked by the pages. A font of the system works: `body { font-family: Georgia, serif; }`.
- Never hide what a user needs to work or to be safe: the sign-out, the alerts, the buttons which confirm. Refuse to hide or to disguise a warning.

## When something is wrong

A rule which hides the whole interface hides its settings too: set `custom_css` to `""` with this tool, with `PUT /v1/appearance`, or with `gitness admin appearance update --custom-css ""`.
