# Distribution

How prosa ships. This directory documents the four channels prosa is
published through, plus the release runbook for maintainers.

For the **end-user** install experience see [`../install.md`](../install.md).
This tree is the back-of-house view: what the pipeline actually does, what
the config looks like, and where the secrets live.

## Channels at a glance

| Channel | Doc | Audience | Trigger |
| --- | --- | --- | --- |
| Homebrew | [homebrew.md](homebrew.md) | macOS users | GoReleaser on `v*` tag |
| Shell installer | [install-sh.md](install-sh.md) | Linux + macOS users | Built-in to the repo (`install.sh`) |
| npm | [npm.md](npm.md) | Any platform with Node ≥ 22 | `scripts/publish-npm.sh` on `v*` tag |
| Docker | [docker.md](docker.md) | Self-hosters | GitHub Actions on `v*` tag |

Every channel publishes the **same binary set** built by GoReleaser:
`prosa`, `prosa-server`, `prosa-panel`, for `linux × {amd64,arm64}` and
`darwin × {amd64,arm64}`.

## Release flow at a glance

```
git tag v0.15.2                               ┐
git push --tags                               │  human step
                                              ▼
.github/workflows/release.yml triggers        ┐
   ├─ stop unless the tag is on master        │
   ├─ goreleaser release --clean              │
   │    ├─ build 12 binaries (3 × 2 × 2)      │
   │    ├─ sign + notarize macOS binaries     │
   │    ├─ tar.gz archives                    │
   │    ├─ sha256 checksums.txt               │  one workflow run
   │    ├─ GitHub Release with notes          │
   │    └─ push Homebrew cask to              │
   │       c3-oss/homebrew-prosa              │
   │                                          │
   ├─ scripts/publish-npm.sh                  │
   │    ├─ stamp version into 5 package.json  │
   │    ├─ copy goreleaser bins into npm/     │
   │    ├─ publish 4 platform sub-packages    │
   │    └─ publish @c3-oss/prosa metapackage  │
   │                                          │
   └─ docker buildx — three images            │
        ├─ ghcr.io/c3-oss/prosa:<tag>, :latest│
        ├─ ghcr.io/c3-oss/prosa-server:…      │
        └─ ghcr.io/c3-oss/prosa-panel:…       ┘
```

Maintainer runbook: [release.md](release.md). The runbook covers the
pre-tag checks, the rotation schedule for `HOMEBREW_TAP_TOKEN`, and the
recovery steps when one of the publishers fails mid-run.

## Secrets

Required GitHub Actions repository secrets:

| Secret | Used by | Notes |
| --- | --- | --- |
| `HOMEBREW_TAP_TOKEN` | GoReleaser brew step | Classic PAT with `repo` scope on the external tap repo. Rotated ~every 6 months. |
| `MACOS_SIGN_P12` | macOS signing | Base64-encoded Developer ID Application certificate and private key. |
| `MACOS_SIGN_PASSWORD` | macOS signing | Password for the P12 export. |
| `MACOS_NOTARY_ISSUER_ID` | Apple notarization | Issuer UUID from App Store Connect. |
| `MACOS_NOTARY_KEY_ID` | Apple notarization | Key ID for the team API key. |
| `MACOS_NOTARY_KEY` | Apple notarization | Base64-encoded P8 file for that key. |
| `GITHUB_TOKEN` | GoReleaser + Docker push | Auto-provisioned by Actions; no rotation needed. |

Each job of the release has only the permissions of its channel: `binaries`
writes the release, `docker` writes packages, and `npm` gets a token for OIDC
trusted publishing, so it needs no repository secret.

## What protects a release

- A ruleset lets only administrators of the repository create, move or delete a
  `v*` tag.
- The workflow stops before it uses a secret when the tagged commit is not on
  `master`.
- The workflow names every action by its commit. Dependabot proposes the updates.
- Releases are immutable. GitHub refuses changes to the tag and the files of a
  published release, and signs an attestation of them.
  [install.md](../install.md#check-a-download) shows how to compare a download
  with it.

## Tooling pinning

The release uses the same `devbox.json` toolchain as CI. The release job
runs inside Actions with Go set up from `go.mod` and Node 24 set up via
`actions/setup-node`. GoReleaser itself is pinned via `~> 2` in the action
input.

## Channel diagram

What ends up where on a single `v*` push of a stable release. A
[pre-release](release.md#pre-releases) leaves the casks and `:latest` as they
are.

```
                       GoReleaser
                            │
                            ├─▶  GitHub Release          (tarballs + checksums.txt)
                            │
                            └─▶  c3-oss/homebrew-prosa   (Casks/prosa.rb,
                                Casks/prosa-server.rb, Casks/prosa-panel.rb)

                  scripts/publish-npm.sh
                            │
                            └─▶  npm registry
                                     ├─▶  @c3-oss/prosa
                                     ├─▶  @c3-oss/prosa-darwin-arm64
                                     ├─▶  @c3-oss/prosa-darwin-amd64
                                     ├─▶  @c3-oss/prosa-linux-amd64
                                     └─▶  @c3-oss/prosa-linux-arm64

                  Docker build + push (three images)
                            │
                            ├─▶  ghcr.io/c3-oss/prosa:<tag>, :latest
                            ├─▶  ghcr.io/c3-oss/prosa-server:<tag>, :latest
                            └─▶  ghcr.io/c3-oss/prosa-panel:<tag>, :latest
```

`install.sh` is not a "publish" step — it sits in the repo and pulls from
the GitHub Release. The only way it changes is by editing the script in a
PR. See [install-sh.md](install-sh.md) for the contract.
