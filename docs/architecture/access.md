# Who sees what

A prosa server can hold several organizations. Conversations with agents are
intimate, so the rule behind all others is: a session is its person's, and
nobody else reads it until a rule of the organization says so.

## The model

- An **organization** has people and teams.
- A **person** signs in with one or more addresses. They can be in several teams
  and in several organizations.
- A **role** says what someone may change: `owner`, `admin` or `member`. No role
  opens a conversation.
- A **session** belongs to the person who logged the device in, in the
  organization they chose then. A later push never moves it.
- A **rule** is one sentence: the people of one team can see the figures, or the
  sessions, of another. The same sentence about a team and itself says what its
  people see of each other. No sentence means nothing.
- **Only you** is a mark on a session, and on all its subagents, also those that
  went to another organization of the person. Nobody else sees it, and no total
  counts it. Sharing one again is for the organization it is done in.

There are three levels between two people.

| Level | What it shows |
|---|---|
| nothing | Not even that there is a session |
| figures | When and how long, agent, model, repository, tokens and spend |
| sessions | All of it: prompts, answers, tools, folder, device, profile and the raw file |

The repository is its remote address or its project name. A folder path says
more about a computer than about work, so figures leave it out.

## The rules

`internal/server/access_test.go` reads this table. Each row runs against every
way in: lists, search, a session and its raw file, subagents, live events, every
report and the device names.

| Who looks | At whose session | They see |
|---|---|---|
| Anyone | their own | sessions |
| Someone in a team | a person of that team, with no rule | nothing |
| Someone in a team | a person of that team, with a rule for figures | figures |
| Someone in a team | a person of that team, with a rule for sessions | sessions |
| Someone in a team | a person of a team they can see the figures of | figures |
| Someone in a team | a person of a team they can see the sessions of | sessions |
| Someone in a team | a person of a team that can see theirs | nothing |
| A member | an owner | nothing |
| Someone in no team | anyone else | nothing |
| An owner | anyone else in the organization | figures |
| An admin | anyone else in the organization | figures |
| An admin in a team | a person of a team they can see the sessions of | sessions |
| Anyone who may see sessions | one marked Only you | nothing |
| An owner | one marked Only you | nothing |
| Someone who left | anyone, themselves included | nothing |
| Anyone who saw their sessions | a person who left | sessions |
| An owner | anyone in another organization | nothing |
| A person in two organizations | their own, from the other organization | nothing |
| A device | another person, whatever the rules | nothing |
| A device | its own person | sessions |
| An app token | another person, whatever the rules | nothing |

## Who may change what

| | Member | Admin | Owner |
|---|---|---|---|
| Read who sees whom, and the activity | yes | yes | yes |
| Keep own sessions as Only you | yes | yes | yes |
| Invite, change and remove members and admins | no | yes | yes |
| Make teams and rules | no | yes | yes |
| Make, change and remove an owner | no | no | yes |
| Delete the sessions of someone who left | no | no | yes |
| Start another organization, or delete this one | no | no | yes |

An organization always has an owner: the last one cannot leave or become
something else. It can be deleted when nobody else is in it.

An admin can add themselves to a team and so read more. That is on purpose, since
somebody has to manage the rules, and it is why every change is in the
**activity**, which everyone in the organization reads. Nothing there can be
edited, and it keeps the names of its time. Members do not see the addresses of
people who were invited.

Each organization knows a person by the address they came with. It never shows
another one of theirs.

Several people can manage at once. A form about a person, a team or a rule says
what it was drawn with, and the server refuses it when that has changed since. So
an old page never gives back what someone else took away.

## Where it is applied

The rules are in one SQL expression, `auth.Sight`: a row for each person who sees
another one, and whether that includes sessions. For each call:

1. `auth.Rules` says who may call the procedure: which role in the panel, a
   device, an app token. A procedure without a rule is refused, and fails
   `TestEveryProcedureHasARule`.
2. The interceptor finds the caller and their `Scope`: whose sessions they read,
   and of whom they see figures. Nothing of this is kept between calls, so a
   change holds from the next one on. Live events look again before each batch.
3. Whatever saves a session, or gives out a token, looks once more under a lock
   that a change to the organization also takes (`auth.Hold`). So nothing that was
   on its way lands after someone was removed.
4. The handler queries through `Scope.Reader`. It puts a common table expression
   named `sessions` before the query, with the allowed rows, and with the columns
   that figures do not have already empty. The tables of turns, tools, kinds,
   usage and devices get the same. A filter, a sort, a search or a count works on
   that, so it cannot tell anything about the rest.

What is not there and what may not be seen give the same answer.

Postgres row-level security was the other way. It is not used, for three reasons:

- Full-text search (`@@`) is not a leakproof operator, so under a policy Postgres
  does not use the GIN index for it, and every search reads all turns.
- The role that most small installations connect with is a superuser. Policies do
  not apply to it, and nothing says so.
- Policies hide rows, and figures hide columns.

The price is that a query can forget the reader. The tests ask every procedure
that answers with sessions for those of others, by ID, filter, search and report,
and a new one has to be on one of two lists there.

## Coming, going and moving

- An **invitation** is for an address, with a role and teams. It opens nothing by
  itself. The person signs in with a verified address, reads who would see their
  sessions, and accepts or declines. Changing an invitation makes it a new one,
  and a change of who would see them asks for the answer again, so nobody accepts
  what they did not read.
- Someone who **leaves** or is removed loses the panel, their devices and their
  app tokens at once, and any invitation or login that is not finished. Their
  sessions stay, for whoever could see them. An owner can delete those for good.
  The person's computer has its own copy until `prosa prune` deletes it there. One
  that is sent again is Only you. Coming back takes a new invitation and a new
  login on each device.
- A **device** belongs to one person in one organization. The same computer can
  log in for another one, and gets a second entry. On approval in a shared
  organization, the person chooses if what the computer has from before, and
  prosa does not, is only for them. That is what is marked at first.
- A **session** stays in the organization where it was first sent. After the
  computer logs in to another one, sync says how many it leaves where they are.
  For that, a device gets the IDs of its person's sessions from the same computer
  in every organization, also in one they left. It gets nothing else about them.
- Two **people on one computer** each send what is not on the server yet. For what
  is, a device can ask which of the sessions it holds the other person sent from
  there. It gets a yes for those, and nothing about sessions of other computers.
- **Renaming** changes only the name. **Deleting a team** deletes its rules, so it
  never shows anyone more.
- The first person on a server is the owner in `PROSA_OWNER_EMAILS`. Migration
  `0030` gives them everything there was.

## What a single sign-on needs

The panel proves an address, and the server knows people by address. Another
provider is another way to prove one, in `internal/panel/oauth`. Two things would
be new: a column on `person_emails` with the identity at the provider, since
addresses change, and a table that says which domain joins which organization
and with what role, in place of the invitation. The rules stay as they are.
