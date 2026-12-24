# Languages: prosa-panel

The panel speaks English (`en-US`), Brazilian Portuguese (`pt-BR`) and Spanish
from Spain (`es-ES`). This page says how its texts are written, how each
language sounds, which formats it uses, and how to add another one.

- [What is translated](#what-is-translated)
- [Which language a page is in](#which-language-a-page-is-in)
- [Writing a text](#writing-a-text)
- [Tone and glossary](#tone-and-glossary)
- [Numbers, dates and lengths](#numbers-dates-and-lengths)
- [Room for longer words](#room-for-longer-words)
- [Adding a language](#adding-a-language)
- [Why it is built this way](#why-it-is-built-this-way)

---

## What is translated

Everything the panel says: pages, menus, balloons, charts and their tables,
empty states, errors, confirmations, what scripts write, what a screen reader
hears, page titles, the login and the approval of a CLI login.

These stay as they are:

- what people and agents wrote, and the names of projects, folders, devices and
  profiles;
- commands, paths, and the names of agents, tools and models;
- the badges `goal`, `workflow`, `ralph` and `orch`, which name what ran;
- what the [gallery of parts](design-system.md) says about a part, which is
  documentation. The examples in it are translated;
- themes with a name of their own: Atlas, Nord, Solarized, Dracula, Gruvbox.

**The CLI stays in English.** Agents and scripts read its output, and one
language keeps that output the same on every machine. Its flags and its JSON
never depend on a language. The one page it opens, the end of `prosa login`,
follows the browser.

**The server answers in English**, with a code. The panel turns the code into a
sentence in the owner's language and keeps the original folded under "What the
panel got", where it can be copied into a search or a bug report.

**Machines speak English too.** What a run does and why it ended is stored as its
machine said it. The panel knows the sentences of prosa's own, listed in
`internal/panel/agents_said.go`, and says them in the owner's language. What an
agent, git or the system said stays as it is. A test fails when the runner or the
server no longer says a sentence of the list, and another when they say one that
the list lacks. A sentence that no page shows is named in that test.

---

## Which language a page is in

1. The choice in **Settings**, saved with the other preferences. Every browser
   of the owner gets it.
2. Without a choice, the browser's `Accept-Language`. A region that prosa does
   not have gets its language: `pt-PT` reads `pt-BR`, `es-MX` reads `es-ES`.
3. English.

Before the login there is no owner to ask. The login page follows the browser
and has a link for each language. A language picked there lives in a cookie, and
the login saves it.

An address never names a language, so a link opens in the language of whoever
opens it. A page says its language in `<html lang>` and `Content-Language`. An
open page that asks for a part of itself after the language has changed loads
again, and so does one that the browser brings back with the back button.

---

## Writing a text

The English text is the key. A template reads as the page does:

```html
<h2>{{t "Active days"}}</h2>
<p>{{n .Count "{n} session|{n} sessions"}}</p>
<p>{{rich "[Clear the filters]({url}) or choose a longer window." "url" .URL}}</p>
```

| In a template | In Go | For |
| --- | --- | --- |
| `t "…" "name" .Value` | `l.T` | a text, with values for its `{name}` |
| `n .Count "one\|more"` | `l.N` | a text that depends on a number; `{n}` is the number |
| `rich "…"` | `l.Rich` | a text with `*strong*`, `` `code` `` or `[a link]({url})` |
| `richn .Count "…"` | `l.RichN` | both |

- Scripts have `t('…', {name: value})` and `tn(count, '…')`. The page carries
  their messages, and `assets/words.js` reads them.
- `i18n.Msg("…")` marks a text in a table that `l.T` translates later, or `l.N`
  when it has a form for one and a form for more.
- A note for the translator follows ` // ` and never shows:
  `"Time // column: when a session started"`. The same word with another note is
  another message.
- Write whole sentences. Pieces put together in code fix the order of the words,
  and other languages have another order.
- A value never adds markup, and a link leads inside prosa or to a web page.

Translations are in `Words` of `internal/i18n/pt_br.go` and `es_es.go`, in the
order of the pages. A text without a translation shows in English.

Tests in `internal/panel/messages_test.go` fail when

- a language misses a message, or keeps one that no page uses;
- a translation has other placeholders, another link or too many forms;
- a template, a script or Go code has text for a reader that is not translated.

---

## Tone and glossary

Plain, short and friendly, as in English: no exclamation marks, no jargon, no
filler. Errors say what happened and what to do.

**Portuguese** says "você", in everyday Brazilian Portuguese. Buttons are
infinitives ("Mostrar", "Salvar") and instructions are imperatives ("Escolha um
período maior").

**Spanish** says "tú", as in Spain. "Vosotros" is right for the owner together
with their agents. Buttons are infinitives. Headlines do without a verb where
Portuguese needs one: "En los últimos 7 días: sobre todo storefront".

| English | Portuguese | Spanish |
| --- | --- | --- |
| Home | Início | Inicio |
| Insights | Análises | Análisis |
| Settings | Configurações | Ajustes |
| log, calendar | diário, calendário | diario, calendario |
| session | sessão | sesión |
| parent session | sessão principal | sesión principal |
| subagent | subagente | subagente |
| project, region | projeto, região | proyecto, región |
| device | dispositivo | dispositivo |
| profile | perfil | perfil |
| spend | gasto | gasto |
| window (of time) | período | periodo |
| turn | turno | turno |
| tool call | chamada de ferramenta | llamada a herramientas |
| transcript | transcrição | transcripción |
| delegation | delegação | delegación |
| issues | problemas | problemas |
| flagged | que menciona erros | que menciona errores |
| fan-out | subagentes por sessão | subagentes por sesión |
| punch card | a semana, hora a hora | la semana, hora a hora |
| left open | deixada aberta; "em aberto" beside a name | abierta; "sin cerrar" beside a name |
| app token | token de acesso | token de acceso |
| appearance | aparência | apariencia |
| account | conta | cuenta |
| revoke | revogar | revocar |
| run (of an agent) | execução | ejecución |
| machine | máquina | máquina |
| runner | runner | runner |
| on, away (a machine) | no ar, fora do ar | conectada, sin conexión |
| Can read, Can edit, Full access | Pode ler, Pode editar, Acesso total | Puede leer, Puede editar, Acceso total |
| needs you | precisa de você | te necesita |
| saved for later (runs) | salvas para depois | guardadas para más tarde |
| changes | mudanças | cambios |
| merge | fazer merge | fusionar |
| keep on a branch | deixar em um branch | dejar en una rama |
| discard | descartar | descartar |
| board, card | quadro, cartão | tablero, tarjeta |
| Backlog, To do, In progress, Blocked, Done | Backlog, A fazer, Em andamento, Bloqueado, Concluído | Backlog, Por hacer, En curso, Bloqueado, Hecho |
| comment | comentário | comentario |
| turn (a start of an agent on a card) | turno | turno |
| assign, assignees | atribuir, responsáveis | asignar, responsables |
| ask (an agent, in a comment) | pedir a | pedir a |
| status (of a card) | status | estado |
| review (changes) | revisar | revisar |
| face (of an agent) | rosto | cara |
| role (of an agent) | função | función |
| instructions | instruções | instrucciones |
| what it is for (a skill) | para que serve | para qué sirve |
| version, the newest | versão, a mais nova | versión, la más reciente |
| log out | sair | cerrar sesión |
| estimated | estimado | estimado |
| n/a | n/d | n/d |

"Prompt", "token", "workflow", "skill" and "commit" stay, because that is what people
say. A label that stands beside a name or a number must not need to agree with
it: "em aberto" fits a project of any gender.

---

## Numbers, dates and lengths

`internal/i18n` has the formats. `cldr_test.go` compares them with what CLDR
says, kept in `testdata/cldr.json` and written by `scripts/cldr.mjs`.

| | English | Portuguese | Spanish |
| --- | --- | --- | --- |
| Whole number | 12,480 | 12.480 | 12.480 |
| Four digits | 1,240 | 1.240 | 1240 |
| Short | 1.2M | 1,2 mi | 1,2 M |
| In a sentence | 1.2 million tokens | 1,2 milhão de tokens | 1,2 millones de tokens |
| Money | $1,240.50 | US$ 1.240,50 | 1240,50 US$ |
| Percentage | 12% | 12% | 12 % |
| Clock | 3:04 PM | 15:04 | 15:04 |
| Hour of the day | 3 PM | 15h | 15 h |
| Day | Dec 23 | 23 de dez. | 23 dic |
| First day of the week | Sunday | Sunday | Monday |
| Length | 1h 30m | 1h 30min | 1h 30min |
| How long ago | 3h ago | há 3 h | hace 3 h |

Names sort as a reader looks them up: accents and capitals only decide between
names that are the same without them, and "ñ" follows "n" in Spanish.

The panel leaves CLDR in a few places, where people write differently or a
column is narrow:

- Portuguese says "0 sessões". CLDR puts zero with the singular.
- Lengths have no space inside: "1h 30min".
- "há 3 min" and "hace 3 días" are written out more than the short form of CLDR.
- Short numbers have one decimal.

The words around a number follow what is shown. 1,010,000 rounds to 1, so
Spanish says "1 millón".

---

## Room for longer words

Portuguese and Spanish need about a third more room than English. Columns of
times, lengths, amounts and money take their width from
[tokens](components.md#type-and-space), which start generous for a new language.
The scale of a chart is as wide as its longest label.

`node scripts/layout.mjs <address of the panel>` opens every page in every
language, at 320, 360, 390, 768, 1024 and 1440 px and in both shapes, and lists
what is clipped, squeezed, wrapped, on top of something else, out of its row or
wider than the screen. It needs Chrome and a panel with the [dev
login](../architecture/panel.md#dev-login-development), and takes about a minute.
It changes the settings of that login while it runs and puts them back. The form
that authorizes a device needs a device that asks, so look at that one yourself:
the check only sees the page of a request that expired.

With the dev login there is one more language, `en-XA`: English with accents, a
third longer and between brackets. It shows at a glance what was not translated.
Choose it with `/login?lang=en-XA`, or measure it with
`node scripts/layout.mjs <address> en-XA`.

---

## Adding a language

1. Copy `internal/i18n/pt_br.go` to a file for the new language, such as
   `fr_fr.go`. Change its formats and translate `Words`.
2. Add it to `All` in `internal/i18n/i18n.go`. Settings, the login page and
   `Accept-Language` follow that list.
3. Write what CLDR says with the command at the top of `scripts/cldr.mjs`, with
   the new tag beside the others.
4. Run `go test ./internal/i18n ./internal/panel`. It lists every message that
   is missing and every format that differs from CLDR.
5. Run the layout check, look at the pages, and add the tone and the terms to
   this page. Someone who speaks the language should read it on the screen,
   because a message alone does not show what stands beside it.

The fonts cover languages in Latin script. Another script needs a font too, and
one written from right to left needs work on the styles.

---

## Why it is built this way

- **English as the key.** Templates stay readable, a search for what the screen
  says finds the code, and a missing translation shows English instead of a
  name. Rewording the English text means looking at its translations again, and
  the tests ask for that.
- **A package of prosa's own.** `golang.org/x/text` adds half a megabyte for
  messages and numbers, two more to sort names, and still has no dates, lengths
  or short numbers. The languages here fit in one small package with no
  dependency.
- **A template per language.** The functions are bound to the language when a
  template is first used, so a page looks up its texts in a map and costs the
  same in every language. A language nobody uses takes no memory.
- **No `hreflang`.** It tells search engines about translated addresses. The
  panel is private and has one address per page.
