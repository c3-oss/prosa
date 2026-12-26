# Release runbook

The end-to-end playbook for cutting a release of prosa. If you are not the
maintainer cutting this release, you don't need this file.

## TL;DR

```sh
just ci                              # all lights green locally
just snapshot                        # dry-run goreleaser into dist/
just docker-build                    # check the three images build for your host arch
./bin/prosa --version                # sanity check
git tag v0.15.2
git push --tags
```

The `v*` tag triggers `.github/workflows/release.yml`, which orchestrates
GoReleaser, the npm publish script, and the Docker push. Only an administrator of
the repository can push such a tag, and its commit has to be on `master`.

## Pre-tag checklist

Run from a clean checkout of `master`:

1. **`just ci`** — the full local pipeline. Must be green. This covers:
   - `just tidy-check` — `go.mod`/`go.sum` already tidy.
   - `just gen-check` — no diff after `buf generate`.
   - `just vet` — `go vet` clean.
   - `just lint` — `golangci-lint` clean.
   - `just test-race` — full race-detector test suite.
   - `just build` — all three binaries build.
   - `git diff --exit-code` — no uncommitted regen.

2. **`just snapshot`** — local GoReleaser dry-run.
   - Builds the full matrix into `dist/` without signing or contacting Apple.
   - Renders archives + checksums.
   - Does **not** push to the Homebrew tap or GitHub.
   - Use to confirm there are no GoReleaser config errors before the real
     tag.

3. **`just docker-build`** — Dockerfile builds for the host arch,
   producing `prosa:local`, `prosa-server:local`, and `prosa-panel:local`.
   - `docker run --rm prosa:local --version` should print the same
     version/commit metadata as `./bin/prosa --version`. The other two
     images carry their named binaries.

4. **`./bin/prosa --version`** — confirms the buildinfo ldflags injected
   `Version`, `Commit`, `BuildDate`.

5. **Cross-check `ROADMAP.md`** — is this the release described under
   *Next*? Either way, ROADMAP gets updated as a follow-up PR after the
   release.

6. **Look at the changelog GoReleaser will publish**:

   ```sh
   git log $(git describe --tags --abbrev=0)..HEAD --oneline
   ```

   GoReleaser groups by `feat:` / `fix:` and excludes `docs:` / `test:` /
   `chore:` / `ci:` and merge commits — be sure the user-facing changes
   are conventional-commit-shaped.

## Tagging

prosa follows semver.

```sh
git tag v0.15.2                      # or v0.15.2-rc.1, v0.15.2-beta.1, etc.
git push --tags
```

That's the only manual step.

### Pre-releases

A tag with a hyphen, such as `v1.0.0-rc.1`, is a pre-release. It reaches only
those who ask for it:

| Channel | Pre-release | Install |
| --- | --- | --- |
| GitHub Release | marked as a pre-release, and `install.sh` picks it only by name | `PROSA_VERSION=v1.0.0-rc.1` |
| npm | dist-tag `next` | `npm install -g @c3-oss/prosa@next` |
| Docker | the release tag only | `docker pull ghcr.io/c3-oss/prosa:v1.0.0-rc.1` |
| Homebrew | the casks stay on the last stable release | none |

## What happens after the push

GitHub Actions runs `.github/workflows/release.yml`. The job `binaries` comes
first, then `npm` and `docker` at the same time:

### Job `binaries` — GoReleaser

`goreleaser release --clean` runs in the Actions runner.

- Builds the 12 binaries (3 binaries × 2 OS × 2 arch).
- Signs the six macOS executables with Developer ID Application and waits
  for Apple to accept each one before archiving. Linux builds skip this step.
- Publishes one tar.gz per binary × OS × arch
  (`prosa_<v>_<os>_<arch>.tar.gz`,
  `prosa-server_<v>_<os>_<arch>.tar.gz`,
  `prosa-panel_<v>_<os>_<arch>.tar.gz`) = 12 total.
- Computes `checksums.txt` covering every asset.
- Renders the GitHub Release (title = `prosa v0.15.2`, body = grouped
  changelog).
- On a stable release, pushes `Casks/prosa.rb`, `Casks/prosa-server.rb` and
  `Casks/prosa-panel.rb` to `c3-oss/homebrew-prosa` using `HOMEBREW_TAP_TOKEN`.
  Each cask is pinned to its own binary archive (`ids: [prosa]`,
  `ids: [prosa-server]`, `ids: [prosa-panel]`), so users install separately:
  `brew install c3-oss/prosa/prosa`, `brew install c3-oss/prosa/prosa-server`,
  and `brew install c3-oss/prosa/prosa-panel`.

Keep the [release secrets](README.md#secrets) in GitHub Actions. The
[GoReleaser macOS integration](https://www.goreleaser.com/customization/sign/notarize/)
runs on Linux. Homebrew uses the same archives as GitHub Releases, and
npm takes the signed CLI from the GitHub Release.

### Job `npm`

`scripts/fetch-cli.sh` downloads the signed CLI from the GitHub Release, and
`scripts/publish-npm.sh` publishes it.

- Reads `GITHUB_REF_NAME` (e.g. `v0.15.2`), strips `v` → `0.15.2`.
- Stamps `0.15.2` into all five `npm/*/package.json` files (and into
  the metapackage's `optionalDependencies`).
- Copies binaries from `dist/prosa_<os>_<arch>/prosa` into
  `npm/prosa-<platform>/bin/prosa`.
- Verifies all five versions match (aborts otherwise).
- Publishes the four sub-packages first, then `@c3-oss/prosa`, under the
  dist-tag `latest`, or `next` for a pre-release.

Auth: npm OIDC trusted publishing — the job's `id-token: write` is exchanged
for npm credentials (no stored token).

### Job `docker`

QEMU + Buildx multi-arch build and push. Three images, one per binary,
share the QEMU/Buildx setup and GHCR login. Each image is published with
the release tag, for `linux/amd64` and `linux/arm64`. A stable release also
moves `latest`:

- `ghcr.io/c3-oss/prosa` (CLI)
- `ghcr.io/c3-oss/prosa-server`
- `ghcr.io/c3-oss/prosa-panel`

The Dockerfile is multi-target (one named final stage per binary). The
shared `build` stage is cached by Buildx so all three targets reuse the
same compiled binaries.

Secret used: `GITHUB_TOKEN` (auto).

## Verifying the release

A few minutes after the workflow goes green:

```sh
# Homebrew (installs one cask per binary)
brew update && brew install c3-oss/prosa/prosa          # CLI only
brew install c3-oss/prosa/prosa-server # API server only
brew install c3-oss/prosa/prosa-panel  # web UI only

# install.sh — interactive prompt picks CLI / all / server / panel
curl -fsSL https://raw.githubusercontent.com/c3-oss/prosa/master/install.sh | PROSA_VERSION=v0.15.2 sh
~/.local/bin/prosa --version

# Direct tarball install (or use `install.sh` and set INSTALL_BINS):
mkdir -p /tmp/prosa-install && cd /tmp/prosa-install
curl -fsSL -o prosa-server_0.15.2_darwin_arm64.tar.gz \
  https://github.com/c3-oss/prosa/releases/download/v0.15.2/prosa-server_0.15.2_darwin_arm64.tar.gz
tar -xzf prosa-server_0.15.2_darwin_arm64.tar.gz prosa-server
install -m 0755 prosa-server ~/.local/bin/prosa-server

# npm
npm install -g @c3-oss/prosa@0.15.2
prosa --version

# Docker — three images, one per binary
docker pull ghcr.io/c3-oss/prosa:v0.15.2
docker pull ghcr.io/c3-oss/prosa-server:v0.15.2
docker pull ghcr.io/c3-oss/prosa-panel:v0.15.2
docker run --rm ghcr.io/c3-oss/prosa:v0.15.2 --version
docker run --rm ghcr.io/c3-oss/prosa-server:v0.15.2 --version
docker run --rm ghcr.io/c3-oss/prosa-panel:v0.15.2 --version
```

Each should print the same version, commit, and build date as the
GitHub Release.

## When something fails

### GoReleaser step fails

If signing fails, check that the P12 includes the private key and that
its export password is current. For notarization errors, check the team
issuer UUID and the key ID against the P8 file. If Apple is still processing
a submission when the 20-minute signing step expires, check its status
before retrying the job.

Another possible cause is an expired `HOMEBREW_TAP_TOKEN`. Symptom: the
GitHub Release succeeds, but the brew step errors with a 401. Fix:
rotate the token (see [homebrew.md](homebrew.md#homebrew_tap_token)) and
re-run the failed jobs. npm and Docker go on. The casks do not, so set their
version and checksums in the tap by hand, or tag the next patch.

GoReleaser uploads into a draft and publishes it at the end. When it fails before
that, delete the draft and re-run the job.

Other GoReleaser failures usually surface in the action logs as YAML
schema errors. Reproduce with `just snapshot` locally; iterate.

### npm publish fails

Possible causes:

- **Version drift between sub-packages**: `publish-npm.sh` aborts before
  any publish. Fix the script or the artifacts and re-run the job.
- **Trusted publisher not configured / OIDC exchange failed**: confirm each
  package has a trusted publisher for `c3-oss/prosa` + `release.yml`, and the
  job has `id-token: write` on a GitHub-hosted runner; re-run.
- **One sub-package failed mid-loop**: the script exits non-zero; later
  sub-packages and the metapackage don't publish. Choose "Re-run failed jobs":
  the script leaves the versions that npm already has alone and publishes the
  rest.

A published release cannot change, so a repeated run leaves the binaries alone and
goes on with npm and Docker. When a script itself is wrong, fix it on `master` and
tag the next version.

### Docker push fails

Usually transient (GHCR rate limit, QEMU emulation flake). Re-run the
job.

## Hotfix path

For a fix you want to ship immediately:

1. Make the change on `master` (or branch + PR + merge).
2. Tag `vX.Y.Z+1` (semver patch).
3. Push tags.

There is no separate release branch in this MVP. Every release tag points
to a commit on `master`.

## Post-release

After all four channels confirm the new version is live:

- Write the notes of a minor or major release by hand, for people who upgrade:
  `gh release edit v1.2.0 --notes-file notes.md`. GoReleaser lists the commits since the
  tag before, which for a stable release is its last candidate. The files of a published
  release cannot change, and its notes can.
- Update [`../../ROADMAP.md`](../../ROADMAP.md) — move what was under
  *Next* into the relevant section, queue the next thing.
- Close the GitHub milestone (if you use them).
- Drink coffee.

## Pre-release rotation reminders

- `HOMEBREW_TAP_TOKEN` — rotate every 6 months. Mark it on your calendar
  the day you generate it.
- `GITHUB_TOKEN` — auto-rotated by Actions; no manual step.
- `PROSA_ADMIN_TOKEN`, `PROSA_PANEL_COOKIE_KEY` — these aren't release
  secrets; they live on your prod environment. Rotate on a schedule
  appropriate for your deployment.
