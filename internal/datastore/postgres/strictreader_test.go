package postgres

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/authzed/spicedb/internal/datastore/common"
)

type fakeQuerier struct {
	err error
}

func (mc fakeQuerier) QueryFunc(ctx context.Context, rowsFunc func(ctx context.Context, rows pgx.Rows) error, sql string, optionsAndArgs ...any) error {
	return mc.err
}

func (mc fakeQuerier) QueryRowFunc(ctx context.Context, rowFunc func(ctx context.Context, row pgx.Row) error, sql string, optionsAndArgs ...any) error {
	return mc.err
}

func (mc fakeQuerier) ExecFunc(_ context.Context, _ func(ctx context.Context, tag pgconn.CommandTag, err error) error, _ string, _ ...any) error {
	return mc.err
}

/*
NOTE: these tests aren't in a tabular format because we want to
assert require.ErrorsAs against different kinds of errors,
but you can't write a tabular test that takes different kinds of
errors in a struct because you lose type information.
*/

func TestStrictReaderDetectsLagErrors_NoErrors(t *testing.T) {
	mc := fakeQuerier{}
	reader := strictReaderQueryFuncs{
		wrapped: mc,
	}
	for _, err := range runQueries(t.Context(), reader) {
		require.NoError(t, err)
	}
}

func TestStrictReaderDetectsLagErrors_MissingRevisionInvalidArg(t *testing.T) {
	// missing revision on replica - invalid argument
	mc := fakeQuerier{
		err: &pgconn.PgError{Code: "22023", Message: "is in the future"},
	}
	reader := strictReaderQueryFuncs{
		wrapped: mc,
	}
	var expectedErr common.RevisionUnavailableError
	for _, err := range runQueries(t.Context(), reader) {
		require.ErrorAs(t, err, &expectedErr)
	}
}

func TestStrictReaderDetectsLagErrors_MissingRevisionOnReplica(t *testing.T) {
	// missing revision on replica
	mc := fakeQuerier{
		err: &pgconn.PgError{Message: "replica missing revision"},
	}
	reader := strictReaderQueryFuncs{
		wrapped: mc,
	}
	var expectedErr common.RevisionUnavailableError
	for _, err := range runQueries(t.Context(), reader) {
		require.ErrorAs(t, err, &expectedErr)
	}
}

func TestStrictReaderDetectsLagErrors_GuardRaise(t *testing.T) {
	// The inline guard raises by casting a marker string to boolean, which
	// Postgres reports as an invalid-input-syntax error carrying the marker. This
	// pins the contract between replicaRevisionGuardExpression and the error
	// classification, since the two are only connected through the message.
	mc := fakeQuerier{
		err: &pgconn.PgError{
			Code:    "22P02",
			Message: `invalid input syntax for type boolean: "replica missing revision (replica snapshot 100:105:102 does not contain revision 99:104:)"`,
		},
	}
	reader := strictReaderQueryFuncs{
		wrapped: mc,
	}
	var expectedErr common.RevisionUnavailableError
	for _, err := range runQueries(t.Context(), reader) {
		require.ErrorAs(t, err, &expectedErr)
	}
}

func TestStrictReaderDetectsLagErrors_SerializationError(t *testing.T) {
	// serialization error due to conflicting WAL changes on replica
	mc := fakeQuerier{
		err: &pgconn.PgError{Code: "40001"},
	}
	reader := strictReaderQueryFuncs{
		wrapped: mc,
	}
	var expectedErr common.RevisionUnavailableError
	for _, err := range runQueries(t.Context(), reader) {
		require.ErrorAs(t, err, &expectedErr)
	}
}

func TestStrictReaderDetectsLagErrors_UnrelatedError(t *testing.T) {
	// bubbles up unrelated error
	mc := fakeQuerier{
		err: common.NewSerializationError(fmt.Errorf("augh")),
	}
	reader := strictReaderQueryFuncs{
		wrapped: mc,
	}
	var expectedErr common.SerializationError
	for _, err := range runQueries(t.Context(), reader) {
		require.ErrorAs(t, err, &expectedErr)
	}
}

func runQueries(ctx context.Context, reader strictReaderQueryFuncs) []error {
	return []error{
		reader.ExecFunc(ctx, nil, "SELECT 1"),
		reader.QueryFunc(ctx, nil, "SELECT 1"),
		reader.QueryRowFunc(ctx, nil, "SELECT 1"),
	}
}

func TestCommittedFrontier(t *testing.T) {
	for _, tc := range []struct {
		snapshot string
		expected uint64
	}{
		{"100:100:", 100},
		{"100:105:100,102", 105},
		{"100:105:100,103,104", 103},
		{"100:105:100,101,102,103,104", 100},
	} {
		t.Run(tc.snapshot, func(t *testing.T) {
			var s pgSnapshot
			require.NoError(t, s.ScanText(pgtype.Text{String: tc.snapshot, Valid: true}))
			require.Equal(t, tc.expected, s.committedFrontier())
		})
	}

	// A write's revision marks its own xid committed, so the replica must have
	// completed everything up to and including the write.
	var s pgSnapshot
	require.NoError(t, s.ScanText(pgtype.Text{String: "736:736:", Valid: true}))
	require.Equal(t, uint64(737), s.markComplete(736).committedFrontier())
}

// Newfront fork: --datastore-read-replica-revision-guard picks the predicate.
func TestReplicaRevisionGuardSelectsPredicate(t *testing.T) {
	snapshot := pgSnapshot{xmin: 755, xmax: 757, xipList: []uint64{755}}

	standbySafe := snapshot.replicaContainsRevisionPredicate(ReplicaRevisionGuardStandbySafe)
	require.Contains(t, standbySafe, "pg_snapshot_xmin(pg_current_snapshot()) >= '757'::xid8")
	require.Equal(t, standbySafe, snapshot.replicaContainsRevisionPredicate(ReplicaRevisionGuardStandbySafeInline),
		"standby-safe-inline uses the same predicate, only inline")

	legacy := snapshot.replicaContainsRevisionPredicate(ReplicaRevisionGuardLegacy)
	require.Equal(t, legacy, snapshot.replicaContainsRevisionPredicate(""), "the zero value is the default, upstream's guard")
	require.Equal(t,
		"pg_snapshot_xmax(pg_current_snapshot()) >= '757'::xid8 AND NOT EXISTS ("+
			"SELECT 1 FROM pg_snapshot_xip(pg_current_snapshot()) AS replica_xip "+
			"WHERE replica_xip < '757'::xid8 AND replica_xip <> ALL (ARRAY['755'::xid8]::xid8[]))",
		legacy, "legacy is upstream v1.57.1's predicate")

	reader := strictReaderQueryFuncs{revision: postgresRevision{snapshot: snapshot}, guard: ReplicaRevisionGuardLegacy}
	require.NotContains(t, reader.addAssertToSelectSQL("SELECT 1"), "pg_snapshot_xmin")
}

func TestReadReplicaRevisionGuardOption(t *testing.T) {
	config, err := generateConfig(nil)
	require.NoError(t, err)
	require.Equal(t, ReplicaRevisionGuardLegacy, config.readReplicaRevisionGuard)

	config, err = generateConfig([]Option{ReadReplicaRevisionGuard("")})
	require.NoError(t, err)
	require.Equal(t, ReplicaRevisionGuardLegacy, config.readReplicaRevisionGuard)

	config, err = generateConfig([]Option{ReadReplicaRevisionGuard("standby-safe")})
	require.NoError(t, err)
	require.Equal(t, ReplicaRevisionGuardStandbySafe, config.readReplicaRevisionGuard)

	config, err = generateConfig([]Option{ReadReplicaRevisionGuard("standby-safe-inline")})
	require.NoError(t, err)
	require.Equal(t, ReplicaRevisionGuardStandbySafeInline, config.readReplicaRevisionGuard)

	_, err = generateConfig([]Option{ReadReplicaRevisionGuard("xmin")})
	require.ErrorContains(t, err, `unknown read replica revision guard "xmin"`)
}

// Newfront fork: only "standby-safe" checks the replica first, and only for a
// revision with its own transaction ID, read through a connection that can
// send batches.
func TestCheckFirstOnlyWithStandbySafe(t *testing.T) {
	withTxID := postgresRevision{
		snapshot:     pgSnapshot{xmin: 755, xmax: 757, xipList: []uint64{755}},
		optionalTxID: xid8{Uint64: 756, Valid: true},
	}
	withoutTxID := postgresRevision{snapshot: withTxID.snapshot}
	batcher := &pgx.Conn{}

	for _, tc := range []struct {
		name     string
		reader   strictReaderQueryFuncs
		expected bool
	}{
		{"standby-safe", strictReaderQueryFuncs{batcher: batcher, revision: withTxID, guard: ReplicaRevisionGuardStandbySafe}, true},
		{"standby-safe, revision without a transaction ID", strictReaderQueryFuncs{batcher: batcher, revision: withoutTxID, guard: ReplicaRevisionGuardStandbySafe}, false},
		{"standby-safe, no batcher", strictReaderQueryFuncs{revision: withTxID, guard: ReplicaRevisionGuardStandbySafe}, false},
		{"standby-safe-inline", strictReaderQueryFuncs{batcher: batcher, revision: withTxID, guard: ReplicaRevisionGuardStandbySafeInline}, false},
		{"legacy", strictReaderQueryFuncs{batcher: batcher, revision: withTxID, guard: ReplicaRevisionGuardLegacy}, false},
		{"zero value", strictReaderQueryFuncs{batcher: batcher, revision: withTxID}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			txID, ok := tc.reader.checkFirstTxID()
			require.Equal(t, tc.expected, ok)
			if ok {
				require.Equal(t, uint64(756), txID)
			}
		})
	}
}
