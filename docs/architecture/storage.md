# Architecture: raw files

`internal/server/rawstore` keeps the raw file of every session as the agent wrote
it. This page explains the design. How an owner sets it up is in
[`../self-hosting.md`](../self-hosting.md#where-the-raw-files-go).

Two rules come before everything else:

- The last good copy of a file never goes, whatever fails in between.
- The server says that it has a file only while it does. `prosa prune` deletes the
  copy of a device on that word.

## Backend

A backend stores bytes under a key. `Backend` has seven methods: `Prepare`, `Put`,
`Create` (only if there is none), `Open` (whole or a range), `Size`, `Remove` and
`Close`. A file shows up whole or not at all, and what is wrong comes back as a
`Problem`: a sentence that says what happened and one that says what to do.

| Kind | How |
| --- | --- |
| `file` | Standard library, inside an `os.Root`. Writes to `.parts`, syncs, renames |
| `s3` | `minio-go` |
| `gs` | The JSON API over `net/http`, with `golang.org/x/oauth2/google` |
| `azblob` | The REST API over `net/http`, signed here |
| `sftp` | `golang.org/x/crypto/ssh` and `pkg/sftp`. Writes to `.parts`, renames |
| `postgres` | Rows of 1 MB in `storage_blobs` |

The official client of Google adds 25 MB to the server and the one of Azure 3 MB.
The few calls that prosa needs are about 200 lines each. WebDAV, SMB and NFS are a
mounted folder.

`conformance_test.go` holds one set of tests, and every backend passes it against a
real server or an emulator: whole reads and ranges, large files, overwriting,
removing, missing files, a write that breaks off, two writers, odd names, wrong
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
mark, the write and the removal go through that handle (`Hold`). SFTP has no such handle.
What follows from that is [below](#what-sftp-cannot-prove).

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

## What SFTP cannot prove

Every request over SFTP names a path, and the disk behind that path can be swapped between
two of them. Looking at the mark more often makes that moment shorter and never closes it.
So one rule holds instead: **what prosa reads over SFTP is no reason to delete a file
anywhere.** Such a place is `Unproven`.

- `ConfirmRaw` does not confirm a file there, and `Manifest` says so beforehand. `prosa
  prune` keeps the file of the device.
- A move to SFTP keeps the old copies, and refuses to remove them on the way.
- Clean leaves an old copy while the file of its session is over SFTP, and does not count it
  in the job.
- A push that goes to SFTP leaves the version before it as an old copy when that one is in
  another kind of place. One that was over SFTP too is replaced.

The panel and the command line say this before the move, the clean or the prune starts.
Files over SFTP are deleted as in any other place, when the file that counts is in one that
can prove it.

What stays possible: when the disk behind the SSH server is swapped during a write or a
removal, that write or removal happens on the disk that is there. A file can then be missing
on the right disk, and a private transcript or a gap can stay on the wrong one, where prosa
does not look for it. A check finds what is missing, and the device still has it to send
again.

A folder that is mounted from another machine, with SMB or sshfs, can be swapped on that
machine in the same way. prosa cannot see that, and treats it as any folder.

## Compression

A packed file is a row of zstd frames with 256 KB of the original each, and a table
of their sizes at the end: the
[seekable format](https://github.com/facebook/zstd/blob/dev/contrib/seekable_format/zstd_seekable_compression_format.md)
of the zstd project. `zstd -d` opens it without prosa, and a range opens only the
frames it touches. `raw_hash` is always the hash of the original, and
`raw_stored` says what the file takes.

Made-up transcripts shrink three to five times, at 100 to 200 MB/s on one core,
and the window of 64 KB that the panel asks for opens in under a millisecond.
Compression is on for `PROSA_STORAGE*` and off for `PROSA_S3_*`, whose buckets may
have other readers.

There is no encryption by prosa itself. Postgres holds the same words in the clear,
disks and clouds encrypt already, and a lost key would lose every file.

## What the server vouches for

`Manifest` tells a device which hashes the server has. It leaves out the hash of a
session whose file has a problem, and of every session in a place that no setting
names or that has no mark (`Held`). The device then keeps its copy and sends it
again. For a file over SFTP it lists the hash and sets `unproven`: nothing is sent again, and
the device keeps its copy.

`ConfirmRaw` goes further: the server reads the file whole and compares it, there and
then. `prosa prune` asks this for each session right before it deletes the local file.
When an older server lacks the call, the device reads the whole copy itself.

## Jobs

A move, a check and the removal of old copies are rows in `storage_jobs`. One runs
at a time. Whoever holds its lease works on it: a server, or the command line while
it follows the job. When that process dies, the next one goes on 15 seconds later.

**Move** sends new files to the target first, then goes over every session whose
`raw_uri` is elsewhere, so it needs no list of its own. For each file it:

1. reads it and compares it with `raw_hash`,
2. writes it under a new key, reads it back and compares again,
3. changes the row if it still names the old file, and notes the old copy in
   `storage_copies`,
4. removes the old copy, if that was asked. One that could not be removed is counted in
   `kept_files` and stays for Clean.

**Check** reads every file, or only looks at sizes. One that is missing or damaged, or
that cannot be read, is repaired from an old copy when a good one is left. Its bytes are
stored under a new key where new files go, and read back. The old copy itself is never used
again, because a removal of it whose answer was lost may still arrive. When there is no good
copy, or it cannot be stored, the file goes into `storage_problems`, and
`sync_state.last_hash` of its session is emptied. From then on the manifest no longer
confirms the file: `prosa prune` keeps the device's copy, and the next `prosa sync` sends it
again. Only a whole read clears a problem.

All numbers survive a server that dies: what is done is counted from the sessions or from
the copies that are left, a repair is counted where it is written, and the failed files are
saved together with the point that the job has reached.

**Clean** removes old copies. It reads the file that took the place of each one
first, because this may be the last good copy, and looks again when the session gets another
file meanwhile. When it begins, it writes its `job_id` on the copies that are there, and goes
over those. A copy that prosa did not write, or whose
place is not set up, is counted in `kept_files`, stays, and can still repair a file. One that
its place refuses to delete is counted there too, after a few tries.

Trouble with a place says nothing about its files, so a job waits until the place is
back, also when a connection ends in the middle of a file. When the place answers and one
file still cannot be read, such as on a bad part of a disk, the job tries it again for about
15 seconds, or once when a right is missing. Then it notes the file and goes on. Any other
error is tried three times and then pauses the job.

## Locks

Postgres advisory locks keep pushes, jobs and servers out of each other's way:

| Lock | Held by | For |
| --- | --- | --- |
| `hashtext(session)` | push, move, repair, removal | one change of `raw_uri` at a time; also asked when a commit got no answer |
| `(2, 0)` shared | a push while it commits | the current place stays while it does. If it changed during the upload, the push stores its file again |
| `(2, 0)` | choosing a place, starting a move | waits for those pushes, so a move sees their files |
| `(3, 0)` | giving a place its ID | two servers that start together agree on one |
| `(4, 0)` | applying a migration | of two servers that start together, one applies it and the other goes on |

## Tables

| Table | What it holds |
| --- | --- |
| `storage_places` | ID, `base`, address and name of each place |
| `storage_choice` | The place for new files, when the owner chose one |
| `storage_jobs` | Kind, state, progress and lease of each job |
| `storage_problems` | Sessions whose file is missing, damaged, unreadable or out of reach |
| `storage_copies` | Files that no session names anymore |
| `storage_blobs` | The files themselves, for the `postgres` place |

Going back to the version before these tables is refused while any file is where that
version cannot read it: in Postgres, packed, outside one bucket of one S3 service, or in
a place that got another address. Move the files to the bucket of `PROSA_S3_*` first.
`storage_places` stays when the other tables go, so the next upgrade knows the mark that
is in the bucket.

## Not here

- Files that no session names and no table knows, from a server that died between
  writing a file and its row. They take room and do no harm.
- Rules that move files by age, or a place for each project.

## Adding a backend

Implement `Backend`, give it a scheme in `address.go`, and add it to `TestBackends`
and to `docker-compose.test.yml`.
