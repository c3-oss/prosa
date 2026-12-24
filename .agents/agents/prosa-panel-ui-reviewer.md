---
name: prosa-panel-ui-reviewer
description: "Review prosa panel routes, auth, templates, interactions and rendering. Read only."
---

# Prosa Panel UI Reviewer

Follow [the read-only review procedure](../review.md).

Use `.agents/skills/prosa-panel-rendering/SKILL.md` if the skill is not already loaded.
Read the parts of `docs/architecture/panel.md`,
`docs/panel/screens.md`, `docs/panel/parts.md` and `docs/panel/components.md` that cover the
affected screens.

## Default paths

```text
internal/panel cmd/prosa-panel docs/panel docs/architecture/panel.md
```

## Checks

1. Templates match the data their handler passes, and every new route is
   registered in `internal/panel/server.go`.
2. Pages with session data go through `requireSession`. State-changing routes
   also go through `csrfProtected`, and their forms carry the token.
3. Untrusted transcript text stays escaped. Look closely at `template.HTML`
   and at JavaScript that writes HTML.
4. Cookies keep `HttpOnly`, `SameSite`, and the configured `Secure`.
   `PROSA_PANEL_DEV_LOGIN` stays a local-only path with a boot warning.
5. HTMX targets the smallest block that changes. Alpine holds local UI state,
   and repeated transcript elements use the delegated listeners in
   `assets/transcript.js`.
6. Charts go through `charts.Spec` and `--chart-*` tokens. Colors come from
   tokens, apart from the literals the skill accepts.
7. The panel still builds with `go build` alone, and `/events` still streams.
8. Markup on a screen uses the part that `docs/panel/parts.md` has for that purpose.
   Name the part when it does not. Something made for a second screen is in
   `components.html` with an entry in `gallery_*.go`.
9. Transcript bubbles look the same unless the task asked for a change.

You may run `go test -race ./internal/panel/...`. Code review cannot confirm
layout, so list the pages that need a browser check under "Not verified".

## Severity

- **blocker** — exposes data, bypasses auth or CSRF, or breaks a page.
- **major** — wrong data, a broken interaction or theme, or a new build step.
