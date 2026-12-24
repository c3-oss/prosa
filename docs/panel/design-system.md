# Design system: prosa-panel

prosa has a design system that the panel shows itself. Every shared part is at
`/design` in a panel with the [dev
login](../architecture/panel.md#dev-login-development), drawn by the templates,
styles and scripts of the screens. [parts.md](parts.md) is the same catalog as
text, for whoever has no browser at hand.

- [Why a gallery of our own](#why-a-gallery-of-our-own)
- [How it stays true](#how-it-stays-true)
- [Who opens it, and what it costs](#who-opens-it-and-what-it-costs)
- [Adding a part](#adding-a-part)
- [What the browser still draws](#what-the-browser-still-draws)
- [What is not one part yet](#what-is-not-one-part-yet)

---

## Why a gallery of our own

The panel is Go templates, HTMX, Alpine, a little JavaScript and plain CSS in one
binary with no build step. A design system has to fit that, or it becomes a second
panel to keep up.

| Way | For prosa | Verdict |
| --- | --- | --- |
| **A gallery the panel serves** | Runs what the screens run, in every theme, shape and language. Nothing to install. | **Chosen.** Gitea and Forgejo do it in Go: [`/devtest`][gitea] exists only in development, and Forgejo has [`/-/demo`][forgejo]. |
| Typed Go components ([templ][templ]) | Checks the data of a part when it compiles. | No. It generates code, so it is a build step, and every screen would be written again. |
| Web components | One tag per part. | No. HTMX needs [extra steps][htmx] inside a shadow root, ARIA cannot point across one, and the first paint waits for a script. |
| Storybook | Rich tools around a part. | No. For HTML it [asks your server][storybook] for the markup, so the gallery is needed anyway, plus Node. |
| Lookbook, Pattern Lab, Fractal | Made for this. | No. The first is only for Rails, and the other two are archived. |
| Documents alone | Cheap. | Not enough. Nobody sees a state, and a table does not fail when a part changes. |

What others learned:

- **[pkg.go.dev removed its style guide][pkgsite]** because the plan to serve it never
  happened. This one is a link in the top bar.
- **Gitea's pages have markup written by hand** beside the real templates, which can
  drift. Here an example runs as it is shown.
- **GOV.UK feeds its site, its examples and its tests from one file per part**
  ([how][govuk]), and once kept about ten template languages alive before it went
  [back to one][govuk-one]. prosa has one catalog and one language.
- **Primer tests every preview for accessibility** ([how][primer]) and leaves contrast
  out. prosa measures the contrast of every theme in `tokens_test.go`, and the page
  of colors shows it.
- **37signals ships [plain CSS][campfire]** with no build step and no library of parts.
  Class names and tokens go a long way before anything else is needed.

[gitea]: https://github.com/go-gitea/gitea/tree/main/templates/devtest
[forgejo]: https://codeberg.org/forgejo/forgejo/src/branch/forgejo/routers/web/web.go
[templ]: https://github.com/a-h/templ
[htmx]: https://htmx.org/examples/web-components/
[storybook]: https://github.com/storybookjs/storybook/blob/next/code/frameworks/server-webpack5/README.md
[pkgsite]: https://github.com/golang/pkgsite/commit/70d3c43e7532ac761bae551f673b59a6513eef09
[govuk]: https://github.com/alphagov/govuk-frontend/blob/main/docs/contributing/testing.md
[govuk-one]: https://github.com/alphagov/govuk-design-system-architecture/blob/main/decision-records/003-templating-languages.md
[primer]: https://github.com/primer/view_components/blob/main/test/accessibility_test.rb
[campfire]: https://dev.37signals.com/modern-css-patterns-and-techniques-in-campfire/

---

## How it stays true

- **One catalog** in `internal/panel/gallery_*.go`. A part says what it is for, when
  not to use it, its keys and what a screen reader hears, and has its examples.
- **An example is template source plus data.** The text that is shown is the text that
  runs, among the templates of the screens. Its sessions are made up and go through
  the code that builds the pages.
- **States come from the style sheets.** `gallery.js` repeats each rule for `:hover`,
  `:focus-visible` and `:active` under a class and holds it, so there is no second
  style for a picture of a state.
- **Width is a window.** The examples open in a frame of 1024, 768, 390 or 320 px, so
  the rules for narrow screens count.
- **Nothing leaves it.** Forms, HTMX and requests stop on the page.
- **Tests refuse the rest.** A shared template, class or color without an entry fails,
  and so do a control with a look of its own, a field that the browser draws,
  `confirm()`, and a color that is no token.

What the gallery says about a part is documentation, so it is in English like `docs/`
and marked as such. What stands inside an example goes through `t`, in the language
picked on the page, and uses only messages that the panel has. That keeps some 300
messages for the few who write templates out of the memory of everyone else.

---

## Who opens it, and what it costs

Whoever signs in to a panel with `PROSA_PANEL_DEV_LOGIN`. Its data are made up, but it
is a tool for building the panel and not part of the product, so a panel in use has no
link and no address for it. There is no setting of its own.

| | |
| --- | --- |
| The binary | 0.3 MB of 24, with the parts that came with it |
| A page that is not the gallery | none of the gallery |
| Every page | `fields.js`, 10 KB, and `select.js`, 13 KB, which only the gallery needs so far |
| Home | `day.js`, 10 KB |

---

## Adding a part

A part is made when a second screen needs it. Until then it stays with its screen.

1. Look in [parts.md](parts.md) by what you want to do. Most screens need nothing new.
2. Put the markup in `templates/components.html` and the style in `controls.css` or
   `components.css`, with tokens for every color and size.
3. Add an entry to `gallery_controls.go`, `gallery_content.go` or `gallery_data.go`,
   with the states it can be in, very long text and very many entries. `Also` holds the
   names other people know it by.
4. Run `just parts`, and look at it in Sharp and Round, in a light and a dark theme,
   and at 390 px.
5. For something that is pressed or written in, add a flow to `scripts/parts.mjs`.
   `node scripts/parts.mjs <address of the panel>` uses the parts with the mouse and
   with keys at three sizes, and opens every page of the gallery at 320 px.

`Proposal` marks a part that no screen has yet.

---

## What the browser still draws

Everything a person presses, writes in or is asked belongs to the panel. The real
element is always there underneath, so keys, forms and screen readers work as usual.

| Drawn by the browser | Here |
| --- | --- |
| List of a `<select>` | `select.js` draws it |
| Calendar of a date field | `day.js` draws it. A day can also be written, in digits alone too. Without the Popover API the field of the browser comes back |
| `confirm`, `alert`, `prompt` | a dialog, with `data-confirm` or `window.ask` |
| Messages about a wrong field | below the field, by `fields.js` |
| Checkbox, radio button | the real field with the drawing of the theme |
| Arrows of a number | two buttons, and the wheel leaves the number alone |
| Cross of a search, colors of a filled-in field | the colors of the theme |
| Balloon of a `title` | `tips.js` draws it |

These stay, on purpose:

- **Scrollbars.** They follow the light or dark theme through `color-scheme`. People set
  their width and whether they show, and a bar of our own would take that away.
- **Selected text, spelling marks and the menu of the right button** belong to the
  person's system.
- **The list of names or passwords a browser saved.** Fields that do not want it say
  `autocomplete="off"`.
- **The keyboard of a phone.** `type` and `inputmode` choose it.
- **The window to pick a file.** No screen has a file field. A test refuses one, and also
  fields for a color, a time or a range, until there is a part for it.

---

## What is not one part yet

Things on the screens that are close to each other and have a reason, or are waiting
for a decision:

| What | Where | Why it stays |
| --- | --- | --- |
| Four kinds of what floats: filter menu, list of the calendar, dropdown, balloon | everywhere | Each opens from something else. On phones only the filter menu has no dimmed ground behind it |
| Two ways to sort | tables have buttons, projects and sessions have links | A link keeps the order in the address |
| Carets that fold a message or a tool call | transcript | The look of the transcript is settled |
| Link to a repository | list of projects, open session, page of a project | The same icon with other words around it |
| Previous and next | calendar, subagents | `.steps` is shared, and the markup of the two differs in what HTMX does |
| Indent of "4 more" below a day | Home, projects, calendar | 54 px fits the clock of Portuguese and Spanish. In English it is 20 px left of the titles |
| Clock of a narrow list in Round | sessions on phones | "12:09 AM" is 1 px wider than `--w-clock`, so that title starts on a line of its own |
| A new app token | Settings | It has no Copy button. `copy` has one |
