package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// reconcileNow is the clock the reconciliation tests use. It is the testTime
// the seed helpers write, so ages are exact.
func reconcileNow(t *testing.T) time.Time {
	t.Helper()
	return mustParse(testTime)
}

func TestRecordHangupSentCountsAttemptsAndSetsMarker(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	seedLiveCall(t, s, "c-mark", "ending", "v3:mark")
	at := reconcileNow(t).Add(5 * time.Second)

	for i := 0; i < 2; i++ {
		if err := s.RecordHangupSent(ctx, "c-mark", at); err != nil {
			t.Fatalf("RecordHangupSent: %v", err)
		}
	}
	var attempts int
	var marked string
	if err := s.db.QueryRow(`SELECT hangup_attempts, hangup_requested_at FROM calls WHERE id = 'c-mark'`).
		Scan(&attempts, &marked); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || marked != at.UTC().Format(storageTime) {
		t.Fatalf("attempts=%d marked=%q, want 2 and %q", attempts, marked, at.UTC().Format(storageTime))
	}
	if err := s.RecordHangupSent(ctx, "missing", at); !errors.Is(err, ErrCallNotFound) {
		t.Fatalf("missing call error = %v, want ErrCallNotFound", err)
	}
}

func TestListEndingForReconcileRespectsCutoffAndHangupSeen(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	seedLiveCall(t, s, "c-old", "ending", "v3:old")
	seedLiveCall(t, s, "c-seen", "ending", "v3:seen")
	seedLiveCall(t, s, "c-active", "active", "v3:active")

	// c-old was last touched at testTime. A cutoff after it selects it.
	cutoff := reconcileNow(t).Add(time.Minute)
	got, err := s.ListEndingForReconcile(ctx, cutoff, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("ending calls = %d, want c-old and c-seen", len(got))
	}

	// A hangup event marks c-seen as confirmed by Telnyx. It must drop out.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO call_events (call_id, owner_user_id, seq, kind, occurred_at, recorded_at, provider)
		VALUES ('c-seen', 'alice', 99, 'hangup', ?, ?, 'telnyx')`, reconcileNow(t).UTC().Format(storageTime), reconcileNow(t).UTC().Format(storageTime)); err != nil {
		t.Fatal(err)
	}
	got, err = s.ListEndingForReconcile(ctx, cutoff, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "c-old" {
		t.Fatalf("ending calls = %+v, want only c-old", got)
	}

	// A cutoff at the call's own timestamp is not strictly older, so it is not
	// yet due.
	got, err = s.ListEndingForReconcile(ctx, reconcileNow(t), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("ending calls at the boundary = %d, want none (strictly older than 60 s)", len(got))
	}
}

func TestListEndingForReconcileIsBoundedByLimit(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	for _, id := range []string{"c-b1", "c-b2", "c-b3"} {
		seedLiveCall(t, s, id, "ending", "v3:"+id)
	}
	got, err := s.ListEndingForReconcile(ctx, reconcileNow(t).Add(time.Minute), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("batch = %d, want the limit of 2", len(got))
	}
}

func TestListOverdueCallsSelectsOnlyPastDeadline(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	seedLiveCall(t, s, "c-ring", "ringing", "v3:ring")
	seedLiveCall(t, s, "c-init", "initiating", "v3:init")

	// Both rows are created and updated at testTime with max 600 s. An initiating
	// call is overdue after the slack alone, since its dial already returned. A
	// ringing call needs its full time limit plus the slack.
	slack := 90
	at := func(d time.Duration) time.Time { return reconcileNow(t).Add(d) }

	got, err := s.ListOverdueCalls(ctx, at(time.Duration(slack-1)*time.Second), slack, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("just before the slack overdue = %d, want none", len(got))
	}

	got, err = s.ListOverdueCalls(ctx, at(time.Duration(slack)*time.Second), slack, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "c-init" {
		t.Fatalf("after the slack overdue = %+v, want only the initiating call", got)
	}

	got, err = s.ListOverdueCalls(ctx, at(time.Duration(600+slack-1)*time.Second), slack, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("just before the ringing deadline = %d, want only the initiating call", len(got))
	}

	got, err = s.ListOverdueCalls(ctx, at(time.Duration(600+slack)*time.Second), slack, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("after the ringing deadline = %d, want the ringing and the initiating call", len(got))
	}
}

func TestListOrphanedTerminalStopsAtMaxAttempts(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	seedLiveCall(t, s, "c-orph", "failed", "v3:orph")
	seedLiveCall(t, s, "c-done", "failed", "v3:done")
	if _, err := s.db.ExecContext(ctx, `INSERT INTO call_events (call_id, owner_user_id, seq, kind, occurred_at, recorded_at, provider)
		VALUES ('c-done', 'alice', 99, 'call.reconciled', ?, ?, 'internal')`, reconcileNow(t).UTC().Format(storageTime), reconcileNow(t).UTC().Format(storageTime)); err != nil {
		t.Fatal(err)
	}

	cutoff := reconcileNow(t).Add(time.Minute)
	got, err := s.ListOrphanedTerminal(ctx, orphanBounds(t, cutoff, 3), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "c-orph" {
		t.Fatalf("orphans = %+v, want only c-orph (c-done is reconciled)", got)
	}

	for i := 0; i < 3; i++ {
		if err := s.RecordHangupSent(ctx, "c-orph", reconcileNow(t)); err != nil {
			t.Fatal(err)
		}
	}
	got, err = s.ListOrphanedTerminal(ctx, orphanBounds(t, cutoff, 3), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("orphans after max attempts = %d, want none", len(got))
	}
}

// orphanBounds builds the sweep bounds the worker uses by default: the Telnyx
// clamp of 30 to 14400 seconds, a 30 second ring timeout and a 60 second grace.
func orphanBounds(t *testing.T, lastHangupBefore time.Time, maxAttempts int) OrphanBounds {
	t.Helper()
	return OrphanBounds{
		LastHangupBefore: lastHangupBefore,
		Now:              reconcileNow(t),
		MaxAttempts:      maxAttempts,
		LimitMin:         30,
		LimitMax:         14400,
		ExpiryPadSeconds: 30 + 60,
	}
}

// TestListOrphanedTerminalSkipsLegsPastTheirDeadline covers the orphan deadline.
// A terminal call with a control id whose leg deadline has passed (dialed_at
// plus the clamped time limit, ring timeout and grace) must not be hung up
// again. A call dialed recently, whose leg may still be up, is still listed.
func TestListOrphanedTerminalSkipsLegsPastTheirDeadline(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	seedLiveCall(t, s, "c-old", "ended", "v3:old")
	seedLiveCall(t, s, "c-recent", "ended", "v3:recent")
	// The old call was dialed long before now, with a 600 second cap: its deadline
	// (dialed + 600 + 90) has passed. The recent one is still inside its window.
	old := reconcileNow(t).Add(-2 * time.Hour).UTC().Format(storageTime)
	recent := reconcileNow(t).Add(-100 * time.Second).UTC().Format(storageTime)
	if _, err := s.db.ExecContext(ctx, `UPDATE calls SET dialed_at = ?, max_duration_seconds = 600, hangup_attempts = 0 WHERE id = 'c-old'`, old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE calls SET dialed_at = ?, max_duration_seconds = 600, hangup_attempts = 0 WHERE id = 'c-recent'`, recent); err != nil {
		t.Fatal(err)
	}

	got, err := s.ListOrphanedTerminal(ctx, orphanBounds(t, reconcileNow(t).Add(time.Minute), 3), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "c-recent" {
		t.Fatalf("orphans = %+v, want only c-recent (c-old is past its deadline)", got)
	}
}

// TestLongQueuedCallIsNotOverdueOrDroppedWhileInsideWindow covers a call that
// waited a long time in the queue. Its created_at is old, but it was dialed
// recently. The provider deadline uses the dial anchor, so the call is neither
// overdue nor dropped from the orphan list while its leg may still be up. Once
// the anchor's window passes, it is overdue.
func TestLongQueuedCallIsNotOverdueOrDroppedWhileInsideWindow(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	seedLiveCall(t, s, "c-queued", "ringing", "v3:queued")
	if _, err := s.db.ExecContext(ctx, `UPDATE calls SET created_at = ?, dialed_at = ? WHERE id = 'c-queued'`,
		reconcileNow(t).Add(-3*time.Hour).UTC().Format(storageTime),
		reconcileNow(t).Add(-time.Minute).UTC().Format(storageTime)); err != nil {
		t.Fatal(err)
	}

	// Ringing: 600 s cap, 90 s slack. The anchor is one minute before now.
	const slack = 90
	got, err := s.ListOverdueCalls(ctx, reconcileNow(t), slack, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("long-queued ringing call overdue inside its window = %d, want none", len(got))
	}
	// The anchor is now-60 s, so the watchdog deadline is anchor+600+90 = now+630 s.
	// Just before it the call is not overdue; at it, it is.
	got, err = s.ListOverdueCalls(ctx, reconcileNow(t).Add(629*time.Second), slack, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("one second before the dial window = %d overdue, want none", len(got))
	}
	got, err = s.ListOverdueCalls(ctx, reconcileNow(t).Add(630*time.Second), slack, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "c-queued" {
		t.Fatalf("at the dial window = %+v, want c-queued", got)
	}

	// Terminal with a recent dial: still listed as an orphan inside its window.
	if _, err := s.db.ExecContext(ctx, `UPDATE calls SET status = 'ended', ended_at = ? WHERE id = 'c-queued'`,
		reconcileNow(t).UTC().Format(storageTime)); err != nil {
		t.Fatal(err)
	}
	got2, err := s.ListOrphanedTerminal(ctx, orphanBounds(t, reconcileNow(t).Add(time.Minute), 3), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got2) != 1 || got2[0].ID != "c-queued" {
		t.Fatalf("orphans = %+v, want c-queued inside its dial window", got2)
	}
	if got2[0].DialedAt.Format(storageTime) != reconcileNow(t).Add(-time.Minute).UTC().Format(storageTime) {
		t.Fatalf("DialedAt = %v, want the recorded dial anchor", got2[0].DialedAt)
	}
}

// TestControlIDWriteSetsDialedAtOnceAndNeverOverwrites covers the dial anchor.
// Each of the writers that first records a control id sets dialed_at to that
// moment, and a later write with a different id never moves it.
func TestControlIDWriteSetsDialedAtOnceAndNeverOverwrites(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	first := reconcileNow(t).Add(10 * time.Second)
	later := reconcileNow(t).Add(time.Hour)

	if err := s.InsertCall(ctx, newCallInsert("c-anchor", "alice", "alice-tel", "alice-ai", "k-anchor")); err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimQueuedCall(ctx, "c-anchor", mustParse(testTime)); err != nil {
		t.Fatal(err)
	}
	dialedAt := func() string {
		var v sql.NullString
		if err := s.db.QueryRowContext(ctx, `SELECT dialed_at FROM calls WHERE id = 'c-anchor'`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v.String
	}
	if v := dialedAt(); v != "" {
		t.Fatalf("dialed_at before any control id = %q, want NULL", v)
	}

	if _, _, err := s.RecordProviderCallControlID(ctx, "c-anchor", "alice", "v3:first", first); err != nil {
		t.Fatal(err)
	}
	if got, want := dialedAt(), first.UTC().Format(storageTime); got != want {
		t.Fatalf("dialed_at after the first control id = %q, want %q", got, want)
	}

	// The control id is already set, so a later bind from a stream start frame
	// writes nothing and must not move the anchor.
	bound, err := s.BindStreamControlID(ctx, "c-anchor", "v3:second", later)
	if err != nil {
		t.Fatal(err)
	}
	if bound {
		t.Fatal("stream bind replaced a recorded control id")
	}
	if got, want := dialedAt(), first.UTC().Format(storageTime); got != want {
		t.Fatalf("dialed_at after a repeat write = %q, want it kept at %q", got, want)
	}
}

// TestRecordCallControlIDSetsDialedAtOnceFromWebhook covers the webhook's
// control-id writer. A call with no control id gets dialed_at at the first
// write. The test makes only that one write; the no-overwrite rule is covered
// for the other writers by TestControlIDWriteSetsDialedAtOnceAndNeverOverwrites.
func TestRecordCallControlIDSetsDialedAtOnceFromWebhook(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	if err := s.InsertCall(ctx, newCallInsert("c-hook", "alice", "alice-tel", "alice-ai", "k-hook")); err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimQueuedCall(ctx, "c-hook", mustParse(testTime)); err != nil {
		t.Fatal(err)
	}
	first := reconcileNow(t).Add(5 * time.Second)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordCallControlID(ctx, tx, "c-hook", "v3:hook", first); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var got sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT dialed_at FROM calls WHERE id = 'c-hook'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := first.UTC().Format(storageTime); got.String != want {
		t.Fatalf("dialed_at = %q, want %q", got.String, want)
	}
}

// TestWriteCallSignalSetsDialedAtOnFirstControlID covers the signal writer. A
// signal that carries a control id for a call without one sets dialed_at, and a
// signal with no control id leaves it NULL. A later signal with a control id
// does not move it.
func TestWriteCallSignalSetsDialedAtOnFirstControlID(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	if err := s.InsertCall(ctx, newCallInsert("c-sig", "alice", "alice-tel", "alice-ai", "k-sig")); err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimQueuedCall(ctx, "c-sig", mustParse(testTime)); err != nil {
		t.Fatal(err)
	}
	dialedAt := func() string {
		var v sql.NullString
		if err := s.db.QueryRowContext(ctx, `SELECT dialed_at FROM calls WHERE id = 'c-sig'`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v.String
	}
	write := func(from, to string, controlID string, at time.Time) {
		t.Helper()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		cur, err := ReadCallForSignal(ctx, tx, "c-sig")
		if err != nil {
			t.Fatal(err)
		}
		if cur.Status != from {
			t.Fatalf("status = %q, want %q", cur.Status, from)
		}
		if err := WriteCallSignal(ctx, tx, cur, to, "call.test", "", "evt-"+at.Format("150405"), controlID, at); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}

	// The claimed call is initiating with no control id. A signal that carries
	// none leaves the anchor unset, and the status still moves.
	write("initiating", "initiating", "", reconcileNow(t))
	if v := dialedAt(); v != "" {
		t.Fatalf("dialed_at after a signal with no control id = %q, want NULL", v)
	}

	first := reconcileNow(t).Add(20 * time.Second)
	write("initiating", "ringing", "v3:sig", first)
	if got, want := dialedAt(), first.UTC().Format(storageTime); got != want {
		t.Fatalf("dialed_at after the first control id = %q, want %q", got, want)
	}

	// A later signal with the same column already set does not move the anchor.
	write("ringing", "active", "v3:other", reconcileNow(t).Add(time.Hour))
	if got, want := dialedAt(), first.UTC().Format(storageTime); got != want {
		t.Fatalf("dialed_at after a later signal = %q, want kept at %q", got, want)
	}
}

// TestBindStreamControlIDSetsDialedAtWhenFirstRecorded covers the stream bind
// as the first writer. A call with no control id whose stream start frame
// proves one gets dialed_at at that moment. Each other writer's first write is
// covered by the test above.
func TestBindStreamControlIDSetsDialedAtWhenFirstRecorded(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	if err := s.InsertCall(ctx, newCallInsert("c-bind", "alice", "alice-tel", "alice-ai", "k-bind")); err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimQueuedCall(ctx, "c-bind", mustParse(testTime)); err != nil {
		t.Fatal(err)
	}
	at := reconcileNow(t).Add(15 * time.Second)
	if bound, err := s.BindStreamControlID(ctx, "c-bind", "v3:bind", at); err != nil || !bound {
		t.Fatalf("bind = (%v, %v), want (true, nil)", bound, err)
	}
	var got sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT dialed_at FROM calls WHERE id = 'c-bind'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := at.UTC().Format(storageTime); got.String != want {
		t.Fatalf("dialed_at = %q, want %q", got.String, want)
	}
}

func TestMarkReconcileEndedEndsOnceAndKeepsReason(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	ctx := context.Background()
	seedLiveCall(t, s, "c-rec", "ending", "v3:rec")
	if _, err := s.db.ExecContext(ctx, `UPDATE calls SET outcome_reason_code = 'hangup_requested' WHERE id = 'c-rec'`); err != nil {
		t.Fatal(err)
	}
	now := reconcileNow(t).Add(2 * time.Minute)

	ended, err := s.MarkReconcileEnded(ctx, "c-rec", "", now)
	if err != nil || !ended {
		t.Fatalf("first end = (%v, %v), want (true, nil)", ended, err)
	}
	var status, reason string
	if err := s.db.QueryRow(`SELECT status, outcome_reason_code FROM calls WHERE id = 'c-rec'`).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != "ended" || reason != "hangup_requested" {
		t.Fatalf("status=%q reason=%q, want ended with the existing reason", status, reason)
	}
	if n := countEventsOfKind(t, s, "c-rec", "call.reconciled"); n != 1 {
		t.Fatalf("call.reconciled events = %d, want 1", n)
	}

	ended, err = s.MarkReconcileEnded(ctx, "c-rec", "", now)
	if err != nil || ended {
		t.Fatalf("second end = (%v, %v), want (false, nil)", ended, err)
	}
	if n := countEventsOfKind(t, s, "c-rec", "call.reconciled"); n != 1 {
		t.Fatalf("call.reconciled events after repeat = %d, want still 1", n)
	}
}

func TestMarkReconcileEndedSetsExpiryReason(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	seedLiveCall(t, s, "c-exp", "ending", "v3:exp")
	ended, err := s.MarkReconcileEnded(context.Background(), "c-exp", "reconcile_expired", reconcileNow(t))
	if err != nil || !ended {
		t.Fatalf("end = (%v, %v), want (true, nil)", ended, err)
	}
	var reason string
	if err := s.db.QueryRow(`SELECT outcome_reason_code FROM calls WHERE id = 'c-exp'`).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	if reason != "reconcile_expired" {
		t.Fatalf("reason = %q, want reconcile_expired", reason)
	}
}

func TestMarkReconcileEndedSkipsCallThatIsNoLongerEnding(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "reconcile.db"))
	seedTenants(t, s)
	seedLiveCall(t, s, "c-live", "active", "v3:live")
	ended, err := s.MarkReconcileEnded(context.Background(), "c-live", "", reconcileNow(t))
	if err != nil || ended {
		t.Fatalf("end of an active call = (%v, %v), want (false, nil)", ended, err)
	}
}
