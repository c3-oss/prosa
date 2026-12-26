# Architecture: raw files

`internal/server/rawstore` keeps the raw file of every session as the agent wrote
it. This page explains the design. How an owner sets it up is in
[`../self-hosting.md`](../self-hosting.md#where-the-raw-files-go). It holds the files of
every organization, so all of it is for the [owner of the server](access.md#the-server-itself) alone.

Two rules come before everything else:

- The last good copy of a file never goes, whatever fails in between.
- The server says that it has a file only while it does. `prosa prune` deletes the
  copy of a device on that word.

## Backend

A backend stores bytes under a key. `Backend` has seven methods: `Prepare`, `Put`,
`Create` (only if there is none), `Open` (whole or a range), `Size`, `Remove` and
`Close`. A file shows up whole or not at all, and what is wrong comes back as a
`Problem`: a sentence that says what happened and one that says what to do. The clouds
have `List` too, which tells the names and sizes of many files in one answer.

| Kind | How |
| --- | --- |
| `file` | Standard library, inside an `os.Root`. Writes to `.parts`, syncs, renames |
| `s3` | `minio-go` |
| `gs` | The JSON API over `net/http`, with `golang.org/x/oauth2/google` |
| `azblob` | The REST API over `net/http`, signed here |
| `postgres` | Rows of 1 MB in `storage_blobs` |

What a place says about sizes is not taken for granted. A file without a size cannot be
read, and a range ends after the length that was asked for. A whole read ends one byte after
the size that the database has, and the file counts as damaged. The table of a packed file
is read only when it has no more frames than an original of that size can have: one for each
256 KB.

The official client of Google adds 25 MB to the server and the one of Azure 3 MB.
The few calls that prosa needs are about 200 lines each. WebDAV, SMB and NFS are a
mounted folder.

`conformance_test.go` holds one set of tests, and every backend passes it against a
real server or an emulator: whole reads and ranges, large files, overwriting,
removing, missing files, lists of several pages, a write that breaks off, two writers, odd names, wrong
credentials, a full disk. `just test-storage` starts what it needs.

## Place

A place is a setting (`PROSA_STORAGE`, `PROSA_STORAGE_<NAME>`, or the
`PROSA_S3_*` variables) with its backend. Settings come from the environment only.
A panel that took addresses and passwords would need a store for secrets, and a
stolen browser session could send every file elsewhere.

**Identity.** Each place holds a mark, `prosa-place.json`, with a random ID, and
`storage_places` knows that ID. One rule decides whether prosa may use what is at an
address: it goes by the mark, and never guesses.

| The mark | What happens |
| --- | --- |
| This database knows it | The place opens, also under another address |
| This database does not know it | Refused |
| It cannot be read | Refused |
| There is none, and one is expected | Read only, until the owner accepts the place |
| There is none, and none is expected | A new place: it is registered and gets its mark |

A mark is expected when prosa has used the address before, or when sessions name files
there. The second is an upgrade from before there were marks: 64 of those files are
looked for, and one that is there is enough. "There is none" needs an answer that says
so. S3 gives it only to a key that may list the bucket.

Refused means that prosa neither reads nor writes there. It never replaces or removes a
mark. Whoever wants to use such a place deletes the file by hand.

The mark is read again before every write, read and removal. A job reads it once more
before it believes what it found out about a file, because it may remove another copy
for that reason.

A folder can lead to another disk at any moment, also between the look at the mark and the
write, and that disk may be a copy with the same files. So a folder is opened once, and the
mark, the write and the removal go through that handle (`Hold`). Behind a share that is
mounted from another machine, or behind a service, somebody can still swap a disk there.
prosa cannot see that before it looks at the mark again.

The name of each file begins with the ID of its place too, and on a disk prosa deletes only
files named like that. A file that came there in another way, such as with a bucket that was
copied to a folder, is left for the owner to delete. In `.parts` it removes only what has
the names that prosa gives, a day after it was written.

A place can be inside another one, such as a folder in the folder of another place. Its
`base` then gets a part with its ID, so that no file of one looks like one of the other.

A mark is written only where there is none (`Create`), so two installations that start
on one bucket at the same moment cannot replace each other's. Services that do not know
such a write, as B2, get no mark until the owner accepts the place. Sessions that have files there can be read
meanwhile. Accepting it writes
the mark without that promise, also when a known place has lost its mark, so the owner has
to make sure that no other installation starts there meanwhile. The panel and the command
line say so.

Read only means that sessions can still be opened. Nothing is written or removed, jobs
wait, and the server vouches for no file there. `Accept` ends that. In one transaction it
notes every session in the place as missing and starts a check of every file, which takes
those notes back one by one. Then it writes the mark. This check takes the place of one
that is active. While a move or a clean is active, `Accept` refuses. When no session has a file there, it only writes the mark.

This also refuses places that would have worked, such as a bucket whose mark was
deleted by mistake. A copy of the database knows the same marks, so it needs settings
that name other places.

**`raw_uri`** in `sessions` is the only record of where a file is. It is the `base`
of a place followed by the key,
`<device-id>/<agent>/<YYYY>/<MM>/<session-id>/<place-id>-<random>.<ext>`. Reads go wherever it
points. Files under any other key are found too.

**The current place** takes new files. It is the main one until the owner chooses
another (`storage_choice`). The choice is in Postgres, so it holds for every server.
One that does not know the chosen place refuses new files, because another server may
have moved everything there.

**Health.** The server looks at each place every 30 seconds, and every 5 while one
has a problem. A main place that never worked stops the start. One that worked
before does not: the server runs without it and recovers by itself. One that can be read
and not written, such as a disk that turned read-only, stays open for reading.

A place that sends nothing for a minute in the middle of a file, or takes nothing for five
while a file is sent to it, is given up and counts as one that does not answer. Closing a
file has a minute too.

**Room.** A folder knows its free space. `Outlook` divides it by the pace at which files
grew in the last 90 days, once there are 30 days to go by. The place for new files is almost
full when that room ends within 30 days, or when less than 256 MB is free. The panel says so
on Storage and on Home. A small disk that fills slowly causes no warning until 256 MB are
left, and no cloud tells its room.

## Compression

A packed file is a row of zstd frames with 16 MB of the original each, and a table
of their sizes at the end: the
[seekable format](https://github.com/facebook/zstd/blob/dev/contrib/seekable_format/zstd_seekable_compression_format.md)
of the zstd project. `zstd -d` opens it without prosa, and a range opens only the
frames it touches, each no further than the range goes. `raw_hash` is always the hash of
the original, and `raw_stored` says what the file takes.

**Why 16 MB.** Most of what agents write is screenshots in base64, and they write each one
more than once: Claude Code twice in one line, Codex again whenever it compacts. Base64 alone
shrinks by a quarter. The second copy costs nearly nothing, but only when it is in the frame of
the first, and it often begins megabytes after it. So the length of a frame decides more than the
level does. A sample of real transcripts of all agents, packed by `klauspost/compress`:

| Frame | Level | Shrinks | 64 KB from anywhere, median and p95 |
| --- | --- | --- | --- |
| 256 KB | default | 2.0 times | 0.2 ms, 0.4 ms |
| 4 MB | better | 3.5 times | 0.6 ms, 2.4 ms |
| 8 MB | better | 3.8 times | 0.7 ms, 3.8 ms |
| **16 MB** | **better** | **3.9 times** | **0.7 ms, 6.2 ms** |
| 32 MB | better | 4.0 times | 0.6 ms, 7.7 ms |
| 16 MB | best | 3% smaller than better, at a fifth of its speed | |
| Whole file, `zstd -3 --long=27` | | 4.1 times | reads from the start |

The times are for opening frames that are in memory. The first 64 KB, which the panel asks for
when a session opens, take 0.1 ms with any of them. Packing and opening go through a window of one
frame each, so a move, which works on four files at a time, takes the server to about 550 MB.

**Other ways.** Sharing equal parts between files saves another 12%, and needs a store of
parts, counts of who uses each and a way to collect the rest, where one lost part damages many
sessions. A dictionary helps files under 256 KB, which are 2% of the bytes, and is lost with every
file that needs it.

A range that ends inside a frame does not reach the checksum of that frame. Checks, moves and
`ConfirmRaw` read files whole.

Compression is on for `PROSA_STORAGE*` and off for `PROSA_S3_*`, whose buckets may
have other readers. A move packs what it brings to a place with compression, one file after
the other, and with the removal of old copies it needs little room besides the packed files.

There is no encryption by prosa itself. Postgres holds the same words in the clear,
disks and clouds encrypt already, and a lost key would lose every file.

## What the server vouches for

`Manifest` tells a device which hashes the server has. It leaves out the hash of a
session whose file has a problem, and of every session in a place that no setting
names or that has no mark (`Held`). The device then keeps its copy and sends it
again.

`ConfirmRaw` goes further: the server reads the file whole and compares it, there and
then. `prosa prune` asks this for each session right before it deletes the local file. Any
error on the way is an error of the call, and the device keeps its file.
When an older server lacks the call, the device reads the whole copy itself.

## Push

A push stores its file under a new key. The transaction that names that key in `raw_uri` also
notes the file before it in `storage_copies`, with its hash and size. Only then is that file
removed, and its note after it. So a server that dies in between leaves a file that Clean gets.
One without a random part in its name is only noted, because a server of an earlier version may
still be writing to it. Clean and a move that removes the old copies take it, so no such server
may run then. A file with other bytes that another device had sent is noted as `apart`, because
it may hold turns that the new one lacks. Only Clean takes that one. A push that cannot tell
whether its commit went through does not note its new file, which may be in use.

## Jobs

A move, a check and the removal of old copies are rows in `storage_jobs`. One runs
at a time. A move and a removal end a check that runs, because they read what they need
themselves, and a check of everything ends one that reads less. What such a check has found
stays. The check that follows `Accept` goes on, because until its end every file of the place
counts as missing. Anything else has to wait its turn. Whoever holds its lease works on it: a server, or the command line while
it follows the job. When that process dies, the next one goes on 15 seconds later.

**Move** sends new files to the target first, then goes over every session whose
`raw_uri` is elsewhere, so it needs no list of its own. For each file it:

1. reads it and compares it with `raw_hash`,
2. writes it under a new key, reads it back and compares again,
3. changes the row if it still names the old file, and notes the old copy in
   `storage_copies`,
4. removes the old copy, if that was asked, by way of the [list](#files-to-remove). One
   that its place did not let go is counted in `kept_files`, and the server tries it again.
   One in a place that takes no changes now stays for Clean.

A move is over when no file is left elsewhere but the ones that it could not read in its last
pass. A file that a repair or a push put elsewhere meanwhile gets another pass.

**Check** looks at every file. How closely is in `reads`:

| `reads` | What happens to a file |
| --- | --- |
| `all` | It is read whole and compared with `raw_hash` |
| `near` | The same in a folder and in Postgres. A cloud lists its files, and each one has to be there with the right size |
| `none` | Only that second look, everywhere |

Reading a whole bucket every month costs time and, with some providers, money, so only the
owner asks for it. A list alone condemns no file. One that it lacks is asked for by itself,
and one with another size is read. A file with a known problem is always read. A cloud that
does not let prosa list is asked about each file. `unread_files` counts the files that are
there and were not read, so that nobody calls them intact. A list is asked for again after
an hour, because it says nothing about what went since.

A check waits ten minutes for a place that does not answer. Then it goes on without its files
and counts them in `missed_files`, so that one place that is away does not keep the others
from being looked at. The check after `Accept` waits as long as it takes. A check that the
server began says nothing about files in a place that this server does not know, because
another server may know it.

A file that is missing or damaged, or that cannot be read, is repaired from an old copy when
a good one is left. Its bytes are stored under a new key where new files go, and read back.
The session never gets the old copy itself, because a removal of it whose answer was lost may
still arrive, and a file that is to be removed repairs nothing. A damaged file goes on the list, and one that cannot
be read becomes an old copy. A move that begins in between makes the repair start over, so that no file lands
behind it. When there is no good copy, or it cannot be stored, the file goes into
`storage_problems`, and `sync_state.last_hash` of its session is emptied. From then on the
manifest no longer confirms the file: `prosa prune` keeps the device's copy, and the next
`prosa sync` sends it again. Only a whole read clears a problem.

All numbers survive a server that dies: what is done is counted from the sessions or from
the copies that are left, a repair is counted where it is written, and the failed files are
saved together with the point that the job has reached.

**Routine.** The server starts a check by itself (`Keep`), every month and with `near`, until
the owner says otherwise in `storage_routine`. The first one comes an hour after the first
place was set up. A move that read every file counts as a check, and a check that read less
than the routine asks for does not. A check that was stopped is tried again after a day, and one
that could not go on for a day is ended. None begins while another job is active, or while the
place for new files has a problem. The check after `Accept` begins again an hour after somebody
stopped it, also when the routine is off.

**Losses.** Some files never come back. `storage_problems` notes when the device of a file
heard in its manifest that the server needs it (`told_at`), and when it heard it again in a
later sync (`asked_at`), which shows that the one before did not bring it. Neither counts while
new files cannot be stored. The owner can accept a loss (`accepted_at`) once the device will not
send the file:

- it heard it a second time more than an hour ago, and has not sent it,
- it was revoked,
- or it has not been heard of for 30 days.

A file that is there and cannot be read is no loss, nor is one in a place that is not set up,
and none can be accepted before the check after `Accept` has come to its end. When the session
gets another file, all this begins anew.

Accepting changes nothing about the file. What is damaged stays where it is, every check
reads it again, and the manifest still asks for it, so a device or a disk that has it after
all heals it. Checks and moves count it in `lost_files` and no longer as a failure, a move leaves it
where it is, and the session says that its original is lost.

**Clean** removes old copies. It reads the file that took the place of each one
first, because this may be the last good copy, and looks again when the session gets another
file meanwhile. When it begins, it writes its `job_id` on the copies that are there, and goes
over those. A copy that prosa did not write, or whose
place is not set up or takes no changes, is counted in `kept_files`, stays, and can still repair
a file. Any other goes on the list. One that its place refuses to delete after a few tries is
counted there too, and the server goes on trying.

Trouble with a place says nothing about its files, so a job waits until the place is
back, also when a connection ends in the middle of a file. When the place answers and one
file still cannot be read, such as on a bad part of a disk, the job tries it again for about
15 seconds, or once when a right is missing. Then it notes the file and goes on. Any other
error is tried three times and then pauses the job, and so does a panic. The server goes on.

## Files to remove

`raw_removals` lists the files that no session has any more, and the server removes them
by itself (`Removals`). Whatever takes the name of a file away puts it there in the same
transaction: a push that replaces the file of a session, deleting sessions, with their old
copies, a repair of a damaged file, and the removal of an old copy. The request then removes
files for two seconds, and the server goes on with the rest.

- A push and a job list a new file before they write it, for a day ahead. The transaction that
  gives it to its session takes it off.
- The server counts a try before it removes a file, and only a file without a try is taken off
  the list again. So one row decides between the two: the session has its file, or the
  push is refused and the device sends it again.
- Every file is tried on its own. One that fails waits a minute, then two, then
  four, up to six hours, and is in the way of no other.
- A file in a place that is read only, away or not set up waits for it, and that counts as
  no try. The log says how many there are. One that prosa did not write is left to the owner.
- A file leaves the list only when its place says that it is gone.

## Locks

Postgres advisory locks keep pushes, jobs, changes to an organization and servers out of
each other's way. A number has one meaning:

| Lock | Held by | For |
| --- | --- | --- |
| `hashtext(session)` | push, move, repair, removal of an old copy | one change of `raw_uri` at a time; also asked when a commit got no answer |
| `(1, family)` | push | the subagents of one session are saved one after the other |
| `(2, fingerprint)` | finishing a login | a computer that logs in twice at once stays one device |
| `(3, 0)` | the first sign-in of a person | two at once make one person |
| `(4, person)` | a push while it commits, marking sessions as private, deleting an organization | a subagent finds out that the one above it is private, and nobody ends up without an organization |
| `(5, organization)` shared | whatever saves a session or gives out a token | nobody who was removed lands anything |
| `(5, organization)` | a change to an organization | what it is compared with stays as it was read |
| `(6, person)` | naming or making an organization | nobody has two with one name |
| `(7, 0)` shared | a push while it commits | the current place stays while it does. If it changed during the upload, the push stores its file again |
| `(7, 0)` | choosing a place, starting a move | waits for those pushes, so a move sees their files |
| `(8, 0)` | giving a place its ID | two servers that start together agree on one |
| `(9, 0)` | applying a migration | of two servers that start together, one applies it and the other goes on |

Deleting sessions locks their rows instead, since a lock for each would fill the lock table. A
push, a move and a repair change that row, so they wait too.

## Tables

| Table | What it holds |
| --- | --- |
| `storage_places` | ID, `base`, address and name of each place |
| `storage_choice` | The place for new files, when the owner chose one |
| `storage_jobs` | Kind, cause, state, progress and lease of each job |
| `storage_routine` | How often a check begins by itself, and what it reads |
| `storage_problems` | Sessions whose file is missing, damaged, unreadable or out of reach, when their device heard of it, and when the owner accepted the loss |
| `storage_copies` | Files that no session names anymore, from moves, repairs and pushes. `apart` marks what another device had sent |
| `raw_removals` | [Files to remove](#files-to-remove). It is from migration `0030` |
| `storage_blobs` | The files themselves, for the `postgres` place |

Going back to the version before these tables is refused while any file is where that
version cannot read it: in Postgres, packed, outside one bucket of one S3 service, or in
a place that got another address. Move the files to the bucket of `PROSA_S3_*` first. The same
goes for the files on the list, which has to be empty of them.
`storage_places` stays when the other tables go, so the next upgrade knows the mark that
is in the bucket.

## In the panel

The page speaks of the storage and its location, and never of places, marks or hashes. It
says one thing at a time, the first of these that is so (`storageView.state`): the storage does
not answer, files are missing or damaged, files are moving, it is almost full, all is well.

It says no more than the last check looked at: "intact" after every file was read, "there" after
a list, and "stored" before any check. Files that a check missed make it silent about that check.

The time that a move takes is a range (`moveTime`): twice what the test of the new location and
the size of the files give.

## Not here

- Rules that move files by age, or a place for each project.

## Adding a backend

Implement `Backend`, and `List` when reading a file costs more than asking for it. Give it a scheme in `address.go`, and add it to `TestBackends`
and to `docker-compose.test.yml`.
