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
- A **rule** says what the people of one team see of another: their usage, or their
  full sessions. A rule about a team and itself says what its people see of each
  other. No rule means nothing. A new organization has no team, and so no rule.
- **Private** is a mark on a session, and on all its subagents, also those that
  went to another organization of the person. Nobody else sees it, and no total
  counts it. Sharing one again is for the organization it is done in, and nothing
  is shared while what started it is private.

There are three levels between two people. The API calls the last two `figures` and
`sessions`.

| Level | What it shows |
|---|---|
| none | Not even that there is a session |
| usage only | When and how long, agent, model, repository, tokens and spend |
| full sessions | All of it: prompts, answers, tools, folder, device, profile and the raw file |

The repository is its remote address or its project name. A folder path says
more about a computer than about work, so the usage leaves it out.

## The rules

`internal/server/access_test.go` reads this table. Each row runs against every
way in: lists, search, a session and its raw file, subagents, live events, every
report and the device names.

| Who looks | At whose session | They see |
|---|---|---|
| Anyone | their own | full sessions |
| Someone in a team | a person of that team, with no rule | none |
| Someone in a team | a person of that team, with a rule for usage only | usage only |
| Someone in a team | a person of that team, with a rule for full sessions | full sessions |
| Someone in a team | a person of a team they can see the usage of | usage only |
| Someone in a team | a person of a team they can see the sessions of | full sessions |
| Someone in a team | a person of a team that can see theirs | none |
| A member | an owner | none |
| Someone in no team | anyone else | none |
| An owner | anyone else in the organization | usage only |
| An admin | anyone else in the organization | usage only |
| An admin in a team | a person of a team they can see the sessions of | full sessions |
| Anyone who may see sessions | a private one | none |
| An owner | a private one | none |
| Someone who left | anyone, themselves included | none |
| Anyone who saw their sessions | a person who left | full sessions |
| An owner | anyone in another organization | none |
| A person in two organizations | their own, from the other organization | none |
| A device | another person, whatever the rules | none |
| A device | its own person | full sessions |
| An app token | another person, whatever the rules | none |

## Who may change what

| | Member | Admin | Owner |
|---|---|---|---|
| Read who sees whom, and the activity | yes | yes | yes |
| Make own sessions private | yes | yes | yes |
| Invite, change and remove members and admins | no | yes | yes |
| Make teams and rules | no | yes | yes |
| Make, change and remove an owner | no | no | yes |
| Delete the sessions of someone who left | no | no | yes |
| Delete this organization | no | no | yes |

An organization always has an owner: the last one cannot leave or become
something else. It can be deleted when nobody else is in it. Whoever may be on the
server can [start one of their own](#getting-in), whatever their role in another.

An admin can add themselves to a team and so read more. That is on purpose, since
somebody has to manage the rules, and it is why every change is in the
**activity**, which everyone in the organization reads. Nothing there can be
edited, and it keeps the names of its time. Members do not see the addresses of
people who were invited. Whoever can now be read is also told, as
[below](#telling-who-is-seen).

Each organization knows a person by the address they came with. It never shows
another one of theirs. Two people with one name go by that address too, wherever
they are named, and so does anyone with an address in their name. Nobody can give
two of their own organizations one name. When an invitation brings a second one, the panel adds the address of its owner.

Several people can manage at once, and a page can stay open for days. So whatever
changes, removes, deletes or shares goes with what the page was drawn from, and
the server compares it under the lock of the organization. All of a page is read in
one snapshot, so what it shows and what it is compared with are of the same moment.
A team is its name, its people and the rules about it:

| Asked | Refused when this has changed |
|---|---|
| Change or remove a person, delete the sessions of one who left | their role, their teams, or when they came and left |
| Change or delete a team | that team |
| Change a rule, or add one | what the rule says, or that there was none, or either team |
| Put a person in a team, or invite to one | that team |
| Share private sessions | who sees the person, and how much |
| Accept an invitation | its role, its teams, a name of these or of the organization, or who would see the person |

A change to a team says who comes in and who goes out, and leaves the others where they
are. It is saved only with people who are in the organization. When one of those
chosen has left, the server names them and saves nothing.

An invitation cannot be changed, only cancelled and made again.

### The server itself

| | Anyone in an organization | Owner of the server |
|---|---|---|
| See where the raw files are, how they are, and which are missing | no | yes |
| Move, check and clean them, and change how often they are checked | no | yes |

The **owner of the server** is the person whose addresses are in `PROSA_OWNER_EMAILS`
(`people.founder`). An owner of an organization is somebody else: on a server where
anyone may start one there are many, and the storage has the files of all of them. For everybody else
the panel has no Storage page, and a session whose raw file cannot be read says only that.

The owner of the server learns that a file is missing, and not of whom: a session that they
may not read has no title and no link there. Accepting that it is lost is theirs, though.

## Telling who is seen

When a change lets somebody see more of a person than before, that person gets a
notice in the panel: who it is, if they see usage or full sessions, who gave them that
and when. It says plainly when somebody gave the access to themselves. It stands above
every page until the person puts it away, which counts on every device.

Each change to an organization compares who saw whom before and after it, in its own
transaction. What somebody gained goes to `new_viewers`, one row for each level, and a
row goes away as soon as it is no longer so. From that follows:

- Several changes are one notice, and one that is undone before it was read leaves
  nothing.
- Access that was taken away and comes back later is news again.
- Putting it away deletes the rows up to the last one that the page had. One that came
  later stays.
- What a person gives others themselves is no news to them. Neither is what they
  read in the invitation they accepted. The others are told of who joined, and that
  whoever invited them gave the access.
- The notice is read together with `auth.Sight`, for the person who asks. So it never
  has anyone or anything that the page **Privacy** does not show them, and nobody else gets
  it. It is about the organization that the person is looking at.

## Where it is applied

The rules are in one SQL expression, `auth.Sight`: a row for each person who sees
another one, and whether that includes sessions. For each call:

1. `auth.Rules` says who may call the procedure: which role in the panel, the
   owner of the server, a device, an app token. A procedure without a rule is refused, and fails
   `TestEveryProcedureHasARule`.
2. The interceptor finds the caller. `Caller.Look` then finds their role and their
   `Scope`: whose sessions they read, and of whom they see the usage. It runs in the
   same snapshot as what is read, so nobody gets something of today with a role of
   yesterday. Nothing of this is kept between calls. Live events look again before
   each batch.
3. Whatever saves a session, or gives out a token, looks once more under a lock
   that a change to the organization also takes (`auth.Hold`). So nothing that was
   on its way lands after someone was removed.
4. The handler queries through `Scope.Reader`. It puts a common table expression
   named `sessions` before the query, with the allowed rows, and with the columns
   that usage does not have already empty. The tables of turns, tools, kinds,
   usage and devices get the same. A filter, a sort, a search or a count works on
   that, so it cannot tell anything about the rest.

What is not there and what may not be seen give the same answer.

Postgres row-level security was the other way. It is not used, for three reasons:

- Full-text search (`@@`) is not a leakproof operator, so under a policy Postgres
  does not use the GIN index for it, and every search reads all turns.
- The role that most small installations connect with is a superuser. Policies do
  not apply to it, and nothing says so.
- Policies hide rows, and usage hides columns.

The price is that a query can forget the reader. Two tests watch for that. One asks
every procedure that answers with sessions for those of others, by ID, filter, search
and report, and a new one has to be on one of two lists there. The other reads the code
of the server: a function that gives SQL about sessions to anything but the reader fails
it, unless `withoutScope` in `scope_test.go` names the function and why it may.

## Getting in

A person proves an address with GitHub, and only addresses that are verified there
count. `PROSA_SIGN_UP` of the panel says who may come in with one:

| | `invited` (the default) | `open` |
|---|---|---|
| Someone new without an invitation | gets a page that says that this address has no access | gets an account |
| Someone in an organization | can start others | can start others |
| Someone in none, who is not invited | gets no further | can start one |

The panel sends that with `SignIn` and `Create`, and the server decides with it and
with what it knows of the person. Someone who was removed from their only organization
is a person without one: on a server by invitation they are out.

An **invitation** is for an address, with a role and teams, and has a link. The end of
the link is random. It opens nothing: whoever has it learns the name of the
organization, who invited, and the address it is for. To answer, a person signs in with
that address. They read who would see their sessions, and accept or decline. A change of
who would see them asks for the answer again, so nobody accepts what they did not read.
Declining tells the organization that the address said no, and not whose it is. A link
that was used, cancelled or guessed gives one and the same answer.

An invitation lasts as long as the person who made it could still make it. It goes when
they leave or are removed, and when their new role does not allow it.

Two limits keep one person from filling a server, whichever way it is set:

- 20 organizations started by one person and not deleted;
- 100 invitations of one organization that wait for an answer.

They are `organizationsStarted` and `invitationsWaiting` in the handlers of the server.

## Coming, going and moving

- Someone who **leaves** or is removed loses the panel, their devices and their
  app tokens at once, and any invitation or login that is not finished. Their
  sessions stay, for whoever could see them, and stay under the rules of the teams
  the person was in. The page of teams names who left them. An owner can delete
  those sessions for good. Their raw files go too. The server keeps a
  [list](storage.md#files-to-remove) of those that are not removed yet and goes on by
  itself, and the panel says that some are left.
  The person's computer has its own copy until `prosa prune` deletes it there. One
  that is sent again is private. Coming back takes a new invitation and a new
  login on each device.
- A **device** belongs to one person in one organization. The same computer can
  log in for another one, and gets a second entry. On approval in a shared
  organization, the person chooses if what the computer has from before, and
  prosa does not, is only for them. That is what is marked at first, and what
  happens when the page did not ask because nobody else was there yet.
- A **session** stays in the organization where it was first sent. After the
  computer logs in to another one, sync says how many it leaves where they are.
  For that, a device gets the IDs of its person's sessions from the same computer
  in every organization, also in one they left. It gets nothing else about them.
- Two **people on one computer** each send what is not on the server yet. A device
  can ask which of the sessions it holds are there from another login, also when
  it has a copy from another computer. It gets a yes for those and nothing else,
  the same as when it sends one and is refused.
  `prosa setup` keeps the login that a computer has, as long as the server accepts
  it, so the panel gives the command
  to log in first. Only someone with one organization, on a server where nobody
  else has ever signed in, gets `prosa setup` by itself.
- **Renaming** changes only the name. **Deleting a team** deletes its rules, so it
  never shows anyone more.
- The first person on a server is the owner in `PROSA_OWNER_EMAILS`. Migration
  `0030` gives them everything there was. Their organization learns the address
  that the variable names, when they first sign in with it. Migrating down stops
  when there are other people, private sessions or deleted ones, because the
  version before shows them all. It also stops while raw files wait to be removed,
  because nothing else knows of them.

## What a single sign-on needs

The panel proves an address, and the server knows people by address. Another
provider is another way to prove one, in `internal/panel/oauth`. Two things would
be new: a column on `person_emails` with the identity at the provider, since
addresses change, and a table that says which domain joins which organization
and with what role, in place of the invitation. The rules stay as they are.
