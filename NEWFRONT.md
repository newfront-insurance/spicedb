# Newfront's SpiceDB build

This is Newfront's fork of [authzed/spicedb](https://github.com/authzed/spicedb), which is licensed under
Apache-2.0 (see `LICENSE` and `NOTICE`). We build our own image only to run fixes that upstream has not
released yet. Once upstream releases them, we go back to the upstream image.

## Patches we carry

| Patch | Upstream | Why |
| --- | --- | --- |
| Strict read guard checks the replica's snapshot xmin, behind `--datastore-read-replica-revision-guard=standby-safe` | [#3539](https://github.com/authzed/spicedb/issues/3539), [#3540](https://github.com/authzed/spicedb/pull/3540) (the flag is Newfront only) | EU reads from the Aurora replica missed writes they had a ZedToken for |
| Reads at a write's revision check `pg_xact_status` on the replica first (part of `standby-safe`), and `ComposedTracer` is a pgx batch tracer | [#3543](https://github.com/authzed/spicedb/pull/3543) | Without it, an older transaction left open on the primary sends every newer read to the primary |

Every change on a `release/*` branch beyond its upstream tag is either a patch listed here or Newfront build
tooling (`.circleci/`, `newfront/`, this file).

## Choosing the read replica guard

`--datastore-read-replica-revision-guard` (environment variable
`SPICEDB_DATASTORE_READ_REPLICA_REVISION_GUARD`) decides how a Postgres read replica proves it has the revision
being read:

- `legacy` (default): upstream v1.57.1's guard, so without the flag this build reads exactly like upstream. On a
  hot standby, such as our Aurora replicas, it can serve a read that is missing a write the request's revision
  includes.
- `standby-safe`: the fix above, and the one to run. It is correct on a hot standby.
  - **Reads at a write's revision** (a write's ZedToken, or a quantized revision that names a transaction) first ask
    the replica whether that transaction committed (`pg_xact_status`). This runs in the same round trip as the read,
    so an older transaction left open on the primary doesn't stop them being served from the replica.
  - **Other reads** (`fully_consistent`, and most `minimize_latency`) can still go to the primary while a write
    transaction stays open there, which adds a cross-region round trip in EU.
- `standby-safe-inline`: the same fix without that check-first read: every read keeps the guard inside the reading
  statement. Just as correct. It sends more reads to the primary while a transaction is open there. Use it if the
  batched check-first read causes trouble, instead of going back to `legacy`.

Turn the fix on per environment by setting the variable to `standby-safe`, stage EU first. Each SpiceDB pod logs the
guard it uses at startup (`"revision_guard":"standby-safe"`). An unknown value stops SpiceDB from starting. Unsetting
the variable goes back to upstream's guard without a new image.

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
