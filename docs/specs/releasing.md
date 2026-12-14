# Releasing Structured Vibe

This document defines the release mechanics for Structured Vibe. See
[architecture.md](architecture.md) for the contents of a release.

## Start a release

Wait for CI to pass on `main`, then dispatch the **Release** workflow on `main`.
Use plain SemVer without a `v` prefix. For example:

```bash
gh workflow run release.yml --ref main -f version=0.2.1
```

For a prerelease, pass `-f prerelease=true` and use a version such as
`0.3.0-beta.1`. The GitHub prerelease flag controls classification and draft
retention. The version identifies the CLI and its whole managed payload.

One dispatch captures one exact `main` commit. If `main` advanced since the last
successful CI run, release waits for no checks: it fails before drafting, and
the maintainer can dispatch again after CI succeeds. Do not create a release
or a tag by hand first; the workflow refuses an existing release, draft, or tag
for that version. Dispatches for the same version are serialized.

## Build and publish transaction

1. Check out the dispatch SHA and verify that the CI workflow succeeded on that
   exact commit.
2. Build the OpenCode integration, verify the managed-file manifest, and run
   release checks. Build six archives (Linux, macOS, and Windows, each for
   `amd64` and `arm64`) and `checksums.txt`.
3. Verify the artifact set and checksums, and smoke-test the Linux `amd64`
   archive for the expected CLI version and matching managed payload.
4. Create a GitHub draft pinned to the dispatch SHA. Upload the verified files
   to that draft and verify that GitHub lists the exact asset set as uploaded.
5. Publish the draft as the final operation. GitHub creates the release tag
   from the draft's pinned commit and locks the tag and assets when release
   immutability is enabled.

There is no tag-triggered or release-published workflow. Publication is the
commit point: no public release should appear until verification and uploads
succeed. Do not edit or publish the draft while the workflow is running.

## Failure, cancellation, and retry

- Before draft creation, nothing has been published and there is nothing to
  clean up.
- After draft creation but before the publish request, cleanup on failure or
  cancellation deletes only the current run's draft by its recorded ID. A
  prerelease draft is retained for inspection. The workflow does not delete
  tags or published releases.
- Once the publish request may have been sent, a lost API response or runner
  cancellation can leave its outcome unknown. Cleanup leaves the release alone
  at that point. A runner loss can also prevent cleanup or interrupt recording
  the draft ID. Inspect the run and GitHub's state before retrying.

On success, confirm that the release is published, its tag resolves to the
run's commit, and it has six archives plus `checksums.txt`:

```bash
gh release view 0.2.1 --json url,isDraft,isImmutable,assets \
  --jq '{url,isDraft,isImmutable,assets: [.assets[].name]}'
```

On failure, fix the cause. If an unpublished draft remains, delete it after
inspection before dispatching the same version again. If GitHub already
published the release, verify its assets and commit instead of retrying. A
tag name used by a published immutable release cannot be reused even after
deletion; the failed `0.2.0` attempt is such a case.

The former publish-first workflow and its rollback behavior are described in
[Release Rollback Coverage](release-rollback-coverage.md). That design could
not upload assets after an immutable release was published.

## Installer

The installer selects the platform archive from the release, verifies its
published checksum, installs the CLI and matching managed payload, and prints
next steps. A checksum mismatch is a hard failure. Manual installation remains
supported; to update, rerun the installer.
