# Releases

Every release is tagged `v<version>`, such as `v0.1.0`. `const Version` in `internal/platform/version.go` is the
Owlee version, and `scripts/version.sh` prints it. Only `main` releases.

> [!IMPORTANT]
> A pushed `v*` tag releases its version. `scripts/release.sh` makes the tag; do not push one by hand.

## Create a release

1. Describe each change in a change file with `scripts/change.sh`. The files become the release notes, see
   [Change files](#change-files).
2. Check the entries of the next release:

    ```sh
    scripts/change.sh --notes
    ```

3. Select the version. The script commits and tags it, then asks to push:

    ```sh
    scripts/release.sh
    ```

    The first release takes the version in `internal/platform/version.go` (`0.1.0`) as it is.

4. The tag push runs two workflows. Both run the CI tests first:
    - `.github/workflows/image.yml` tags the image `<version>`, `<major>.<minor>` and `latest` on ghcr.io
    - `.github/workflows/release.yml` creates the GitHub release `v<version>` with the static binaries
      (`owlee-<arch>-linux`, which the agent setup downloads), `LICENSE`, `NOTICE`, `SHA256SUMS` and the notes of the
      version's section in `CHANGELOG.md`. Then it waits up to 30 minutes for the image `<version>` on ghcr.io, and
      sets the version in `https://cdn.coollabs.io/owlee/version.json` with `scripts/sync-cdn.sh`. Without the image,
      the job fails and the CDN keeps the old version

> [!TIP]
> To take back the release commit and tag before the push:
>
> ```sh
> scripts/undo-release.sh
> ```

When a release run fails, fix the cause and run the failed jobs again. Do not move a pushed tag.

## Change files

Every change that users can see has a file in `.changes/`. [`AGENTS.md`](AGENTS.md#change-files) describes the types
and the wording:

```markdown
---
type: fixed
---
Lost the replay of an error event when the replay was still uploading

- The event links the replay when the last segment arrives
```

- `scripts/change.sh` writes a file. It asks for what its flags leave out, and `--notes` prints the entries of the
  next release
- `scripts/release.sh` preselects the version that the files need (a breaking change needs a minor release before
  1.0), writes them under `## [v<version>] - <date>` in `CHANGELOG.md` and removes them
- `scripts/undo-release.sh` brings the files back

## CDN

`scripts/sync-cdn.sh <version>` pushes `json/owlee/version.json` to `main` of `coollabsio/coollabs-cdn`, which
deploys `https://cdn.coollabs.io/owlee/version.json`. It refuses a version older than the one on the CDN. A
pre-release does not change the file.

- The release workflow reads `CDN_TOKEN` from the repository secrets: a fine-grained token for
  `coollabsio/coollabs-cdn` alone, with read and write access to contents
- Cloudflare keeps the file for up to 10 minutes
- To run it by hand, sign in with `gh auth login` and run `gh auth setup-git` first
