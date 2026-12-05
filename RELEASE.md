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

3. Write the license texts of the current dependencies, and commit `THIRD_PARTY_LICENSES` when it changed. The image
   and the release ship the file:

    ```sh
    (cd apps/web && bun install --frozen-lockfile)
    scripts/third-party-licenses.sh
    ```

4. Select the version. The script commits and tags it, then asks to push:

    ```sh
    scripts/release.sh
    ```

    The first release takes the version in `internal/platform/version.go` (`0.1.0`) as it is.

5. The tag push runs `.github/workflows/release.yml`. A push to `main` runs the same workflow up to the image, with
   the image tags `main` and `<short sha>`. Each job starts when the one before it passed:
    1. `ci` runs the CI tests (`.github/workflows/ci.yml`) and builds the static binaries
       (`owlee-<arch>-linux`), which the next jobs use
    2. `build` fails when the tag is not `v` plus the version in `internal/platform/version.go`. It builds and pushes
       the image of each architecture under `<short sha>-<arch>`, then starts it on an
       empty volume with `OWLEE_APP_KEY` and `OWLEE_PUBLIC_ORIGIN` and waits up to 60 seconds for `200` from
       `/api/health/ready`
    3. `merge manifest` tags the multi-arch image `<version>`, `<major>.<minor>` and `latest` on ghcr.io (a
       pre-release gets only `<version>`) and attests its build provenance
    4. `publish release` creates the GitHub release `v<version>` with the static binaries (which the agent setup
       downloads), `owlee.spdx.json` (the SBOM of the `linux/amd64` image), `LICENSE`, `NOTICE`,
       `THIRD_PARTY_LICENSES`, `SHA256SUMS` and the notes of the version's section in `CHANGELOG.md`. It attests the
       build provenance of the binaries
    5. `sync cdn` sets the version in `https://cdn.coollabs.io/owlee/version.json` with `scripts/sync-cdn.sh`. A
       pre-release skips it

    A failed job stops the jobs after it. A failed smoke test leaves the public image tags as they were, and the CDN
    announces a version only after its image and release exist.

> [!TIP]
> To take back the release commit and tag before the push:
>
> ```sh
> scripts/undo-release.sh
> ```

When a release run fails, fix the cause and run the failed jobs again. Do not move a pushed tag.

## Verify a release

The build provenance of the binaries and the image is signed by the workflow run that built them. To check it:

```sh
gh attestation verify owlee-x86_64-linux --repo coollabsio/owlee
gh attestation verify oci://ghcr.io/coollabsio/owlee:<version> --repo coollabsio/owlee
```

The attestation of the image is stored on ghcr.io next to it, as an artifact that refers to the manifest list. The
tags keep the plain manifest list that Coolify pulls.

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
