# Components and tokens: prosa-panel

The shared pieces of the panel. Each lives in a template under
`internal/panel/templates/` and a stylesheet under
`internal/panel/assets/css/`.

---

## Tokens

`assets/css/tokens.css` holds every color, size and duration. Component
styles use the tokens and never literal colors.

### Themes

`<html data-theme>` picks the palette. The catalog is `Themes` in
`theme.go`:

| Id | Name | Light or dark |
| --- | --- | --- |
| `atlas` | Atlas (default) | light |
| `atlas-night` | Night map | dark |
| `almanac` | Almanac | dark |
| `colorblind` | Colorblind | dark |
| `light` | Light | light |
| `nord` | Nord | dark |
| `solarized-dark` | Solarized Dark | dark |
| `solarized-light` | Solarized Light | light |
| `dracula` | Dracula | dark |
| `gruvbox` | Gruvbox | dark |
| `high-contrast` | High Contrast | dark |
| `system` | System | follows the OS |

Each theme sets four groups of color:

| Tokens | Used for |
| --- | --- |
| `--bg`, `--bg-elev-*`, `--text-*`, `--divider`, `--accent`, `--ok`, `--warn`, `--danger` | page, text and controls |
| `--chart-1` to `--chart-8` | chart series |
| `--fam-0` to `--fam-8`, `--land-warm`, `--land-cool` | [regions and projects](#region-and-project-colors) |
| `--relief-0` to `--relief-6` | [counts by day or hour](#relief) |

Atlas and Night map set all of them by hand. The other themes mix the last
two groups from their own chart palette.

### Shapes

`<html data-shape>` sets corners, gaps and the typeface, apart from the
theme. Every theme works with both.

| | Sharp (default) | Round |
| --- | --- | --- |
| Typeface | Overpass | Nunito |
| Control radius | 3 px | 17 px |
| Map tile radius | 0 | 13 px |
| Gap between tiles | 2 px | 5 px |
| Bubble radius | 12 px | 20 px |

### Type and space

- Text: 13, 14, 15 (body), 17, 20, 27 and 34 px, as `--text-xs` to
  `--text-2xl`.
- Overpass Mono for IDs, code and the raw transcript.
- Weights come from `--w-regular`, `--w-medium` and `--w-bold`, because the
  two typefaces need different values for the same emphasis.
- Space: 4, 8, 12, 16, 24, 32, 48 and 72 px, as `--space-1` to `--space-8`.
- Motion: 90 ms and 160 ms. `prefers-reduced-motion` turns it off.

Fonts are self-hosted `woff2` files with their licenses beside them in
`assets/fonts/`.

---

## Region and project colors

A project has the same color on every screen. The color says where the work
happened, so nothing else uses these tokens.

- A **region** gets one of eight families. A new region takes the least used
  one. Sessions with no project are neutral.
- A **project** gets a tone inside its region's family.
- Both are saved under the `atlas.families` preference and stay as assigned.

`families.land(place)` returns the classes, such as `f3 t2`, and `--land`
carries the color inside the element. Three marks use it:

- **plate**: the project's name on its color;
- **swatch**: a small square before a name;
- **tile**, **band** and **block**: areas on the map and the calendar.

---

## Relief

Tints for counts: the year on Home, the punch card and the 53 weeks on
Insights. There are six tints above zero. Each one starts at a round number
about the same factor above the last, so one huge day leaves the others
readable. `relief-key` prints where each tint starts.

---

## Measures

The row of figures on top of Home and Projects: sessions, hours, tokens and
spend. Each has its value, the change from the window before and a short
note. Choosing one redraws the page by it (`?by=`).

**Hours** are the time covered by sessions. Two sessions that run at once
count once. A session that lasts 12 hours or more was left open and adds
none.

**Change** reads "about the same" below half a percent. Tone follows
meaning: more flagged sessions is bad, more spend is neutral.

---

## Filter row

`filters.html` draws it for every data page from a `pageFilters`.

- **Window**: `12h`, `7d`, `30d`, `1y` and `all`, as links.
- **Menus**: one per dimension, with checkboxes, **Apply** and **Clear**.
  The button names the current choice. Long menus have a search box.
- **Chips**: one per active filter. Each removes itself, and **Clear all**
  removes the rest.

It is a plain GET form, so every filtered page is a link.

---

## Charts

A handler builds a `charts.Spec`, `Spec.Plot()` lays it out, and the `chart`
template draws it as inline SVG:

```go
charts.Spec{
    Type: "line", RegionFill: true, Height: 280,
    Labels:   days,
    Datasets: []charts.Dataset{{Name: "tokens", Values: perDay, Class: "s1"}},
}
```

```html
{{template "chart" (list .Tokens.Plot "Tokens over time" "tokens")}}
```

- Two forms: stacked areas and stacked columns. Fewer than three points are
  always columns.
- `Class` colors a series: `s1` to `s8` for chart colors, or region classes.
- Text is HTML over the SVG, so it keeps its size at any width.
- `charts.js` adds a line that follows the pointer or the arrow keys, and a
  tooltip with every series at that point.
- **Show as table** opens the same data as a table.

Smaller pieces in `charts.html`:

| Template | Draws |
| --- | --- |
| `bars` | a ranked list with a bar and a value per row |
| `counts` | the same, with names that link |
| `legend` | the names and totals of a chart's series |
| `relief-key` | the scale of a relief |
| `minimap` | the map with no text, for orientation |
| `delta` | the change from the window before |

---

## Map

`buildMap` lays projects out as a treemap, grouped by region, and the
template places the tiles by percentage.

- Tiles too small to read join a tile for the rest of the region. Regions
  too small for a frame share one.
- A name is set at the largest size that fits without cutting a word.
  `fitLabel` measures it with Overpass's own widths.
- Areas are compressed: ten times the measure is drawn four times larger.
  The note below says so and links to true areas.

---

## Calendar blocks

`calendar_blocks.go` turns sessions into blocks: stretches of work on one
project. Overlapping blocks share the column in lanes, and small neighbours
merge. A block with one session is a link. One with more is a button that
opens its list as a native popover.

---

## Lists

- **Long lists** (`data-more="8"`) show the first rows and a button for the
  rest.
- **Find as you type** (`data-find-in`) filters a list by name and says when
  nothing matches.
- **Session title**: the first prompt with commands, tags and boilerplate
  removed. A title with nothing written by a person is set quieter
  (`is-tool`).

---

## Fleet

The layout of Profiles and Devices: a list on the left that stays in view and
the detail beside it. `fleet.html` holds what they share, including the marks
of each agent.

---

## Transcript

The open session's conversation. Turns are grouped on the server by
`render.GroupTurns`.

- **Your turns** sit on the right in the project's color, as plain text.
  Boilerplate that agents inject is taken out: a slash command becomes a
  chip, and the rest folds into named blocks below. A turn taller than
  560 px opens short, with **Show the whole message**.
- **The agent's turns** sit on the left, rendered as Markdown. Raw HTML in a
  model's answer never reaches the page as markup.
- **Tool calls** in a row fold into one line, such as
  `Read ×3 · Bash ×1`. Each opens on its own.
- **Thinking** folds into a quiet "Processed" line.
- Between turns more than 30 seconds apart, a divider says how long the work
  took.
- The row above a message folds it, and **Collapse all** folds every one.

All of it runs on a fixed number of delegated listeners in `transcript.js`,
so a transcript with thousands of turns stays responsive.

---

## Subagent axis

`branches.go` lays the parent and its subagents on one time axis. Each row
has the title, start, duration and a bar. The parent is on top, and the open
one is marked.

---

## Cost labels

| Label | Meaning |
| --- | --- |
| `$1.20` | calculated from every request |
| `~$1.20` | estimated from the session's total tokens |
| `$1.20 (partial)` | some tokens have no known price |
| `n/a` | no price at all |

A total keeps the weakest label of its parts.
