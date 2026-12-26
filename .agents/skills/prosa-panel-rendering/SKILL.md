---
name: prosa-panel-rendering
description: Use when implementing or reviewing prosa panel routes, auth, templates, HTMX interactions, charts or styles.
---

# Prosa Panel Rendering

The panel ships as one Go binary with embedded assets, so every choice below
keeps `go build` as the only build step.

## Where things live

| Path | Contents |
| --- | --- |
| `internal/panel/server.go` | routes (`routes()`) and view parsing (`loadViews()`) |
| `internal/panel/handlers_*.go` | one file per page or feature |
| `internal/panel/templates/` | `html/template` files |
| `internal/panel/assets/` | JS, fonts, `style.css`, and the `css/` modules |
| `internal/panel/session_index.go` | sessions kept in memory; every page adds up its figures from it |
| `internal/panel/charts/` | `charts.Spec` and its SVG layout |
| `internal/i18n/` | words, numbers and dates of each language |
| `internal/panel/render/` | markdown and turn grouping |
| `internal/panel/session/` | signed session cookie |

`routes()` is the authoritative route list; `docs/architecture/panel.md`
describes each route. Analytics reports appear under `/insights`.

## Which tool for which job

- **Data state: server and HTMX.** Handlers read sessions from the index and
  reports from the cache, and render HTML. HTMX swaps the smallest block that changes.
- **UI state: Alpine.** Transcript search and the Settings pickers.
- **Repeated transcript elements: delegated vanilla JS** in
  `assets/transcript.js`. Transcripts can be long, and one document listener
  stays cheap where per-turn components do not.
- **Charts: server-drawn SVG.** The handler builds a `charts.Spec`, and the
  `chart` template draws its `Plot()`. `assets/charts.js` adds the tooltip.
  The map, the calendar, reliefs and bar lists are HTML.
- **Live updates: SSE** at `/events`, proxied from the server.

Client-side routing, global stores, bundlers, `npm install`, and a browser
charting library are outside the panel's design. Vendoring one prebuilt file
through `embed.FS` is fine.

## CSS

Colors come from the tokens in `assets/css/tokens.css`, so all themes stay
complete. Neutral shadows, rings, scrims, and white mixed into a token are the
accepted literals. A theme sets colors only. Corners, gaps and typeface come
from the shape (`data-shape`), and every theme works with both shapes.
Region and project colors (`--fam-*`, `--land`) say where work happened, so
use them for nothing else.

## Find the part first

Before you write markup, look in `docs/panel/parts.md` by what the person wants to do
("ask before something that cannot be undone", "pick one of a few values"). Each part has
the markup to copy, its keys and when not to use it. `/design` in a panel with the dev
login shows it with its states, in any theme, shape, language and width.

- When a part fits, use its template or class as it is.
- When none fits and one screen needs it, keep it in the file of that screen, made of
  tokens.
- When a second screen needs it, make it a part: markup in `components.html`, style in
  `controls.css` or `components.css`, an entry in `gallery_*.go`, then `just parts`.

Tests refuse a control with a look of its own, a shared template or class without an
entry, a field that the browser draws, `confirm()`, and a color that is no token.
`docs/panel/components.md` has the rules behind the parts, and
`docs/panel/design-system.md` what the browser may still draw.

The transcript bubbles have a settled look: preserve it unless the task asks
for a visual change there.

## Words

The panel speaks three languages. Every text for a reader goes through `t`, `n`,
`rich` or `richn` in templates, `l.T` and the like in Go, and `t()` or `tn()` in
scripts, with the English text as the key. Numbers, dates and lengths come from
the `Locale`. Add the Portuguese and the Spanish to `internal/i18n`, following the
tone and the glossary in `docs/panel/languages.md`. `messages_test.go` fails on
what is missing.

## Auth and CSRF

- App pages go through `requireSession`.
- State-changing routes also go through `csrfProtected`, and their forms carry
  the token.
- The session cookie is HMAC-signed, `HttpOnly`, `SameSite=Lax`, and `Secure`
  when `PROSA_PANEL_PUBLIC_URL` begins with `https://` or
  `PROSA_PANEL_COOKIE_SECURE` is set.
- `PROSA_PANEL_DEV_LOGIN` enables `/dev-login` for local work, logs a warning
  at boot, and is rejected together with secure cookies.

## Adding something

- **Route:** register it in `routes()`, choose its gates, and document it in
  `docs/architecture/panel.md`. Keep `/sessions` and `/sessions/` both
  registered: list and detail are separate patterns.
- **Page template:** add the file and an entry in `loadViews()`.
- **Shared part:** see [Find the part first](#find-the-part-first).
- **Chart:** build the `charts.Spec`, test its layout in `plot_test.go`, and
  call `{{template "chart" (list .Spec.Plot "name" "id")}}`.
- **Env var:** add it to `config.go` and `docs/self-hosting.md`.
- **Asset:** drop it into `internal/panel/assets/`. `embed.go` covers
  top-level `*.js` and `*.css` plus `css/` and `fonts/`; other file types need
  a new embed pattern. New fonts also need an `@font-face` in
  `css/fonts.css`.

## Validation

1. Run `go test -race ./internal/panel/...`.
2. For changes in layout or text, run
   `node scripts/layout.mjs <address of the panel>`. It measures every page in
   every language, six widths and both shapes.
3. When existing screens should look the same, run
   `node scripts/pixels.mjs <panel before> <panel after>`. It compares every page in two
   themes, both shapes and two sizes.
4. When a script of the panel changes, run `node scripts/parts.mjs <address of the panel>`.
   It presses the calendar, the questions, the fields and the lists.
5. For visual changes, start the panel with `PROSA_PANEL_DEV_LOGIN`, open the
   affected pages in a browser, and look at screenshots. Passing tests do not
   prove layout.
6. Exercise the side panel, including `Esc`, when session views change.

## References

- `docs/architecture/panel.md`: routes, auth, SSE proxy, assets.
- `docs/panel/parts.md`: every shared part with its markup.
- `docs/panel/screens.md` and `docs/panel/components.md`: design contract.
- `docs/panel/languages.md`: how texts are written, glossary and formats.
- `docs/panel/design-brief.md`: visual direction.
