# Docs: prosa-panel

Design and surface documentation for the `prosa-panel` binary. For
implementation internals see
[`../architecture/panel.md`](../architecture/panel.md).

## Index

- [Design brief](design-brief.md): direction and visual language.
- [Screens](screens.md): what each screen shows and how it behaves.
- [Design system](design-system.md): why the panel shows its own parts, how to add
  one, and what the browser still draws.
- [Parts](parts.md): every shared part with its markup, written from the gallery.
- [Components](components.md): tokens, shapes, charts, the map, filters and
  the transcript.
- [Languages](languages.md): how the panel's texts are written in English,
  Portuguese and Spanish, with tone, terms and formats.
- [Mock prompts](mock-prompts.md): ready-to-use prompts for generating
  visual mocks with AI.

## Stack (summary)

- Go + `html/template` + `embed.FS`: server-rendered, single binary.
- HTMX for partial swaps: the open session, its transcript pages, earlier
  days on Home.
- Alpine.js for local UI state: transcript search and Settings.
- Charts, map and calendar are laid out in Go and sent as SVG and HTML. A
  small script adds the tooltip.
- Modular CSS via native `@import`, no build step.
- SSE for the count of new and changed sessions.

## Philosophy

- Single binary, zero build step, zero `node_modules`.
- Server-first: data state on the server, UI state on the client.
- One question per screen, answered in its headline.
- Color says where the work happened, everywhere.

## When to update this set of docs

When a design decision affects:

- screen structure → update [`screens.md`](screens.md);
- a shared component → update its entry in `internal/panel/gallery_*.go`, run
  `just parts`, and update [`components.md`](components.md) when a rule changes;
- a text, a term or a format → update [`languages.md`](languages.md);
- palette, typography, spacing or motion → update the
  [design brief](design-brief.md) and the tokens in
  [`components.md`](components.md).

Implementation details live in `cmd/prosa-panel/` and `internal/panel/`, and
are documented in [`../architecture/panel.md`](../architecture/panel.md).

The screenshots show made-up sessions.
