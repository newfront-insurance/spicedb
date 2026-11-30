# Newfront's SpiceDB build

This is Newfront's fork of [authzed/spicedb](https://github.com/authzed/spicedb), which is licensed under
Apache-2.0 (see `LICENSE` and `NOTICE`). We build our own image only to run fixes that upstream has not
released yet. Once upstream releases them, we go back to the upstream image.

## Patches we carry

| Patch | Upstream | Why |
| --- | --- | --- |
| Strict read guard checks the replica's snapshot xmin | [#3539](https://github.com/authzed/spicedb/issues/3539), [#3540](https://github.com/authzed/spicedb/pull/3540) | EU reads from the Aurora replica missed writes they had a ZedToken for |
| `--datastore-read-replica-revision-guard` picks the guard | Newfront only | Lets us go back to upstream's guard with a config change, without a new image |

Every change on a `release/*` branch beyond its upstream tag is either a patch listed here or Newfront build
tooling (`.circleci/`, `newfront/`, this file).

## Choosing the read replica guard

`--datastore-read-replica-revision-guard` (environment variable
`SPICEDB_DATASTORE_READ_REPLICA_REVISION_GUARD`) decides how a Postgres read replica proves it has the revision
being read:

- `standby-safe` (default): the fix above. It is correct on a hot standby, such as our Aurora replicas. While a
  write transaction stays open on the primary, reads at revisions newer than it go to the primary instead of the
  replica, which adds a cross-region round trip in EU.
- `legacy`: upstream v1.57.1's guard. It never sends those reads to the primary, but on a hot standby it can serve a
  read that is missing a write the request's revision includes.

Each SpiceDB pod logs the guard it uses at startup (`"revision_guard":"standby-safe"`). An unknown value stops
SpiceDB from starting. Only switch to `legacy` if the extra reads to the primary cost more than the stale reads; it
brings back the bug this fork exists to fix.

## Branches and versions

- `release/v<upstream version>-newfront` is the upstream release tag plus our patches.
- Image versions are `v<upstream version>-newfront.<n>`, for example `v1.57.1-newfront.1`. Each one is a git tag
  on its release branch, and is never overwritten.

## Releasing an image

1. Push the change to the release branch. CircleCI runs the tests.
2. Tag the commit and push the tag:

   ```sh
   git tag v1.57.1-newfront.1
   git push origin v1.57.1-newfront.1
   ```

   CircleCI tests the tag and pushes `newfront/spicedb:<tag>` (and `<tag>-<sha>`) to the management account's
   ECR in us-west-2. ECR replicates it to eu-central-1 for Stage EU, and the Promote ECR Images step in the
   `api-spicedb` Octopus process copies it to production.
3. Set `.spicedb-version` in the authzed repo to the new tag.

To build locally without pushing: `newfront/build-image.sh v1.57.1-newfront.1` loads `spicedb:v1.57.1-newfront.1`.

## Moving to a new upstream version

Branch from the new upstream tag, cherry-pick the patches above that upstream still hasn't released, and carry
over `.circleci/`, `newfront/` and this file. Drop the guard flag along with the fix once upstream releases it. If
upstream has released every patch, stop using this fork.
