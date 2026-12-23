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
- **Only you** is a mark on a session, and on all its subagents. Nobody else sees
  it, and no total counts it.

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
