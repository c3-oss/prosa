# Design brief: prosa panel

## Context

`prosa-panel` is the web binary of `prosa`. It is the first screen of the
day: you open it, you see what you were working on, you search an old
session, and you look at how your time, tokens and money were spent.

The panel is functional and lean:

- Go + `html/template` + `embed.FS` (single binary, no build step);
- HTMX for partial swaps;
- SSE for the count of new and changed sessions;
- 7 screens: Home, Sessions, Projects, Insights, Profiles, Devices and
  Settings, and People in an organization;
- Auth via GitHub OAuth with a `PROSA_PANEL_DEV_LOGIN` bypass for dev.

## Central direction

The panel is an **atlas of your work**. Every session happened somewhere, in
a repository or a folder, and the whole panel is organized by that place.

- **One question per screen, answered in the headline.** Home: what did I
  work on, and when. Projects: where it went. Insights: what stands
  out. The evidence comes right below the answer.
- **Color says where.** A project has the same color on the map, in the
  calendar, in a list and in its session. Color is not decoration.
- **Dense and calm.** A screen shows a lot, and size, weight and space make
  the order clear. Lines and boxes are few.
- **Each thing once.** A control stands beside what it changes. A filter with
  one option, a chart with one bar and a value that is not there are left out.
- **Words for people.** Titles are what you asked for, with the machine text
  removed. Labels name the thing and its unit.
- **Alone, nothing about others.** With one person there is no organization, no
  person filter and no empty menu. With others, a page is still about the viewer
  until they choose someone, and says whose work it shows.
- **Everything leads somewhere.** A figure, a day, a tile or a name opens
  what is behind it.

It is a notebook to orient yourself, not an operations console.

## Not an SPA

The panel has no client routing, global store, bundler or reactive
framework.

- `html/template` is the renderer.
- HTMX is the swap engine.
- Charts, the map and the calendar are laid out in Go and sent as SVG and
  HTML. No charting library runs in the browser.
- Alpine.js holds local UI state only.
- No build step, no `npm`, no `node_modules`. A vendored library is one
  prebuilt file embedded via `embed.FS`.

Everything ships as **a single binary** with embedded assets.

## Visual language

The look has two independent parts, and both are the choice of each person.

**Theme** sets the colors. The default, Atlas, is a map in daylight: cool
water-grey ground, deep teal ink and accent, and land colors for the regions.
Night map is the same country after dark. Ten more themes give the palette a
different base.

**Shape** sets corners, gaps and typeface:

- **Sharp** has straight edges and tiles side by side, in Overpass. It is
  the default.
- **Round** has soft corners and tiles apart, in Nunito.

Type runs from 13 to 34 px on a body of 15. Figures are tabular. Emphasis
comes from weight and size. IDs and code use Overpass Mono. Fonts are
self-hosted, with no request to another host.

Motion is short (90 and 160 ms) and only answers an action. Pages change at
once, so a press right after a change arrives. Only the map of projects moves, from
one of its views to the next.

[`components.md`](components.md) lists the tokens.

## Surfaces and access

The layout targets a desktop window of 1280 px or more and works down to
390 px. On phones the map becomes bands, the calendar a list, and an open
session covers the page.

- Three languages, with room for the longest words of each.
- AA contrast for text.
- Visible focus rings.
- `prefers-reduced-motion` turns motion off.
- Every chart opens as a table and can be read with the arrow keys.
- Shortcuts never block typing in a field.

## Mocks

Prompts to generate visual mocks with AI are in
[`mock-prompts.md`](mock-prompts.md).

## Expected result

You open the panel in the morning and it tells you, in one sentence, what
you were doing. You see the days, you recognize the projects by color, and
you find the session you want in a couple of steps. Everything loads fast.
Everything fits in one binary.
