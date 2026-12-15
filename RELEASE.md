# Releases

Every release is tagged `v<version>`, such as `v0.1.0`. `const Version` in `internal/platform/version.go` is the
version, and `scripts/version.sh` prints it. Only `main` releases.

> [!IMPORTANT]
> A pushed `v*` tag releases its version. `scripts/release.sh` makes the tag; do not push one by hand.

## Create a release

1. Describe each change in a change file, see [Change files](#change-files). Check the entries of the next release:

    ```sh
    scripts/change.sh --notes
    ```

2. Write the license texts of the current dependencies, and commit `THIRD_PARTY_LICENSES` when it changed. The image
   and the release ship it:

    ```sh
    (cd apps/web && bun install --frozen-lockfile)
    scripts/third-party-licenses.sh
    ```

3. Select the version. The script commits and tags it, then asks to push. The first release takes the version in
   `internal/platform/version.go` as it is.

    ```sh
    scripts/release.sh
    ```

4. The tag push runs `.github/workflows/release.yml`. A push to `main` runs it up to the image, tagged `main` and
   `<short sha>`. Each job starts when the one before it passed:
    1. `ci` runs the CI tests (`.github/workflows/ci.yml`) and builds the static binaries (`owlee-<arch>-linux`)
    2. `build` fails when the tag is not `v` plus the version in `internal/platform/version.go`. It pushes the image of
       each architecture as `<short sha>-<arch>`, starts it on an empty volume with `OWLEE_APP_KEY` and
       `OWLEE_PUBLIC_ORIGIN`, and waits up to 60 seconds for `200` from `/api/health/ready`
    3. `merge manifest` tags the multi-arch image `<version>`, `<major>.<minor>` and `latest` (a pre-release gets only
       `<version>`) and attests its build provenance
    4. `publish release` creates the GitHub release `v<version>` with the static binaries, `owlee.spdx.json` (the SBOM
       of the `linux/amd64` image), `LICENSE`, `NOTICE`, `THIRD_PARTY_LICENSES`, `SHA256SUMS` and the version's
       section of `CHANGELOG.md` as notes. It attests the build provenance of the binaries
    5. `sync cdn` sets the version in `https://cdn.coollabs.io/owlee/version.json`, see [CDN](#cdn). A pre-release
       skips it

    A failed smoke test leaves the public image tags as they were, and the CDN announces a version only after its image
    and release exist.

> [!TIP]
> To take back the release commit and tag before the push:
>
> ```sh
> scripts/undo-release.sh
> ```

When a release run fails, fix the cause and run the failed jobs again. Do not move a pushed tag.

## Verify a release

The workflow run that built the binaries and the image signs their build provenance:

```sh
gh attestation verify owlee-x86_64-linux --repo coollabsio/owlee
gh attestation verify oci://ghcr.io/coollabsio/owlee:<version> --repo coollabsio/owlee
```

## Change files

Every change that users can see has a file in `.changes/`. [`AGENTS.md`](AGENTS.md#change-files) describes the types
and the wording.

- `scripts/change.sh` writes a file. It asks for what its flags leave out
- `scripts/release.sh` preselects the version that the files need, writes them under `## [v<version>] - <date>` in
  `CHANGELOG.md` and removes them
- `scripts/undo-release.sh` brings the files back

## CDN

`scripts/sync-cdn.sh <version>` pushes `json/owlee/version.json` to `main` of `coollabsio/coollabs-cdn`, which deploys
`https://cdn.coollabs.io/owlee/version.json`. It refuses a version older than the one on the CDN, and a pre-release.
Cloudflare caches the file for up to 10 minutes.

- The release workflow reads `CDN_TOKEN` from the repository secrets: a fine-grained token for `coollabsio/coollabs-cdn`
  alone, with read and write access to contents
- To run it by hand, sign in with `gh auth login` and run `gh auth setup-git` first
