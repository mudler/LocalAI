+++
disableToc = false
title = "Theme add-ons"
description = "A theme add-on adds colours to Account > Appearance. It is data with no code, installed from a file."
weight = 25
+++

A **theme add-on** adds a colour theme to **Account > Appearance**, next to the
themes that LocalAI ships. It is a package of data: it has no executable, no
tool, no page and no permission, and it runs no code in the browser or on the
server. The host checks the colours when you install the file, and the browser
checks them again before it draws them.

A theme add-on changes colours only. It cannot restyle the page with CSS, load
an image or a font, or change the layout, the name or the logo of the instance.

## What it looks like for a person

1. An administrator installs the zip of a theme from **Add-ons > Install from a
   file**. An unsigned file needs the tick "I trust this file and want to add
   this theme", because the theme changes what everyone sees. Nothing asks for
   host operations, so the list of grants is empty.
2. The theme shows in **Account > Appearance** after the themes of LocalAI, with
   a preview in the mode of the page. Anyone who may use add-ons can pick it.
3. The pick is saved in the person's own `ui.json` as `addonTheme` (the id of
   the add-on), so it follows them to another device. The bundled theme in
   `palette` stays as it was: it is what shows when the add-on is turned off
   or removed.
4. If the add-on is turned off, removed or no longer valid, the page shows the
   bundled theme at the next read of the list (when the tab comes back, or when
   the Appearance tab opens). The choice stays in `ui.json`, so the theme comes
   back with the add-on.

An accent colour that a person sets in `ui.json` still wins over the accent of
a theme, and it is checked against the colours of the theme.

## The manifest

A theme add-on is a normal add-on manifest with three differences: `kind` is
`"theme"`, there is no `executable`, and the platform is `any`. It needs
`featureLevel` 44. An older host refuses it with the plain reason "needs a
newer LocalAI" instead of showing a half-applied theme.

```json
{
  "schemaVersion": 1,
  "id": "winter-cabin",
  "version": "1.0.0",
  "kind": "theme",
  "os": "any",
  "arch": "any",
  "featureLevel": 44,
  "host": { "min": 1, "max": 1 },
  "api": { "min": 2, "max": 2 },
  "protocol": { "min": 1, "max": 1 },
  "dataFormat": { "min": 1, "max": 1 },
  "capabilities": {
    "theme": {
      "schema": 1,
      "title": { "en": "Winter cabin", "it": "Baita d'inverno" },
      "roles": {
        "dark": {
          "canvas": "#0d1520", "inset": "#0a1119", "card": "#152131", "hover": "#1d2d42",
          "text": "#e6edf5", "muted": "#9fb0c3",
          "accent": "#7fb8ff", "on-accent": "#06111e", "accent-text": "#a9cfff", "accent-wash": "#1a3050"
        }
      }
    }
  }
}
```

The manifest of a theme holds its identity and `capabilities.theme` and
nothing else: no `launchMode`, `data`, `setup`, `i18n` or other capability. The
theme data is in the manifest, so the digest of the zip pins it.

### Theme data

| Field | Rule |
|---|---|
| `schema` | `1`. |
| `title` | Required. A string or a map of language tag to string, at most 200 characters each. |
| `description` | Optional, same form. |
| `roles` | A map of mode (`light`, `dark`) to colour roles. At least one mode. A mode the theme leaves out shows LocalAI. |

A mode must define `canvas`, `card`, `text`, `muted`, `accent` and `on-accent`.
It may define any other colour role of the host by name, without the `--dk-`
prefix: `inset`, `hover`, `edge`, `control-edge`, `accent-text`, `accent-wash`,
`ok`, `on-ok`, `ok-text`, `ok-wash`, the same for `warn` and `error`,
`inverse`, `on-inverse`, `series-1` to `series-6` and `grid`. A role the theme
leaves out keeps the LocalAI colour of that mode.

A colour is `#rrggbb` in lower case. `rgba()`, `var()`, `url()`, names,
three-digit colours and anything else are refused. There is no CSS, no
selector and no image in the data.

### Contrast

The host resolves the colours of each mode (LocalAI's, with the theme's on top)
and checks the text pairs that every bundled theme keeps, at **4.5:1**: text,
muted text, accent text and the text on an accent, on the canvas, the inset, the
card, hover and the washes, and the status colours on their surfaces (the list
is `textPairs` in `pkg/addons/contract/theme_rules.json`). A theme that fails
one pair is refused at install, and the reason names the pair and the ratio:

```text
theme: mode dark: muted on canvas has a contrast of 1.26, below 4.5
```

Because a role you leave out keeps the LocalAI colour, a theme that changes
the surfaces (`canvas`, `card`, `inset`, `hover`) usually has to set the text
roles too.

The browser keeps the same rules in `core/http/react-ui/src/theme/themeRules.json`
and a test holds the two files equal.

## Make the zip

A theme has no executable, so there is no OCI layout to build. Put
`manifest.json` in a folder and pack it:

```bash
node scripts/addons/theme-zip.mjs tests/addons/fixtures/themes/winter-cabin ./out
# ./out/winter-cabin-1.0.0-any-any.zip
```

The zip holds `manifest.json` and the digest manifest of
[Install from a file]({{% relref "/addons/install-and-update" %}}). Install it
as any other file. Nothing signs it (origin "local file, unsigned").

## Not in this version

Animated scenes, background images, a default theme for the whole instance,
theme-defined fonts or corners, and publishing themes in a library are not part
of theme add-ons yet. A library release is matched to an operating system and
an architecture, so a theme is installed from a file.
