package orcasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// Frozen #68 query for result and plan comparisons on synthetic data only.
const priorSettlementSQL = `
		SELECT r.session_id,json_extract(r.record_json,'$.providerHandleChain[#-1].handle.threadId'),
			j.provider_turn_id,json_extract(r.record_json,'$.accountHome.path'),CAST(j.turn_completed_at AS INTEGER)
		FROM journal_items j JOIN agent_session_records r ON r.session_id=j.session_id
		WHERE j.kind='turn' AND j.lifecycle_state='completed' AND j.turn_completed_at > ? AND j.turn_completed_at <= ?
		  AND CASE WHEN json_valid(r.record_json) THEN (
		  j.turn_completed_at=coalesce(
		    CASE WHEN json_type(r.record_json,'$.lastTurn.at')='integer' THEN json_extract(r.record_json,'$.lastTurn.at') END,
            (SELECT MAX(newer.turn_completed_at) FROM journal_items newer
             WHERE newer.session_id=j.session_id AND newer.kind='turn' AND newer.lifecycle_state='completed'))
		  AND json_extract(r.record_json,'$.schemaVersion')=2
		  AND json_extract(r.record_json,'$.sessionId')=r.session_id
		  AND json_extract(r.record_json,'$.provider')='codex'
		  AND json_extract(r.record_json,'$.location.executionHostId')='local'
		  AND json_extract(r.record_json,'$.accountHome.variable')='CODEX_HOME'
		  AND json_extract(r.record_json,'$.providerHandleChain[#-1].handle.provider')='codex'
		  AND json_extract(r.record_json,'$.lastTurn.state')='settled'
		  AND json_extract(r.record_json,'$.lastTurn.outcome')='success'
		  AND (j.codex_thread_id IS NULL OR j.codex_thread_id=json_extract(r.record_json,'$.providerHandleChain[#-1].handle.threadId'))
		  AND (j.codex_turn_id IS NULL OR j.codex_turn_id=j.provider_turn_id)
		  ) ELSE 0 END
		  AND r.session_id COLLATE BINARY > ? AND (? = '' OR r.session_id = ?)
		  AND length(r.session_id)=36 AND r.session_id NOT GLOB '*[^a-fA-F0-9-]*'
        GROUP BY r.session_id HAVING count(DISTINCT j.provider_turn_id)=1
        ORDER BY r.session_id COLLATE BINARY LIMIT ?`

func syntheticJournal(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "agent-session-domain.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE agent_session_records(session_id TEXT PRIMARY KEY,record_json TEXT);
 CREATE TABLE journal_items(session_id TEXT,kind TEXT,lifecycle_state TEXT,turn_completed_at REAL,
 provider_turn_id TEXT,codex_thread_id TEXT,codex_turn_id TEXT)`)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	account, _ := json.Marshal(dir)
	for k := 0; k < 32; k++ {
		id := fmt.Sprintf("00000000-0000-0000-0000-%012d", k)
		at := fmt.Sprintf(`,"at":%d`, n-1-(n-1-k)%32)
		if k == 0 && n < 100 {
			at = ""
		}
		record := fmt.Sprintf(`{"schemaVersion":2,"sessionId":%q,"provider":"codex","location":{"executionHostId":"local","workspaceKind":"folder"},"accountHome":{"variable":"CODEX_HOME","path":%s},"providerHandleChain":[{"handle":{"provider":"codex","threadId":%q}}],"lastTurn":{"state":"settled","outcome":"success"%s}}`, id, account, id, at)
		if _, err := tx.Exec("INSERT INTO agent_session_records VALUES(?,?)", id, record); err != nil {
			t.Fatal(err)
		}
	}
	_, err = tx.Exec(`WITH RECURSIVE nums(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM nums WHERE i+1<?)
 INSERT INTO journal_items SELECT printf('00000000-0000-0000-0000-%012d',i%32),'turn','completed',i,'turn-'||i,NULL,NULL FROM nums`, n)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSettlementScanComparison(t *testing.T) {
	if testing.Short() {
		t.Skip("large journal")
	}
	const n = 47367
	path := syntheticJournal(t, n)
	var baseline []string
	for _, version := range []string{"prior", "new"} {
		query, args := codexSettlementSQL(0, n, "", "", 4)
		if version == "prior" {
			query, args = priorSettlementSQL, []any{0, n, "", "", "", 4}
		}
		db, err := openOrcaDatabase(path)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := db.Query("EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer plan.Close()
		for plan.Next() {
			var a, b, c int
			var detail string
			if err := plan.Scan(&a, &b, &c, &detail); err != nil {
				t.Fatal(err)
			}
			t.Log(version, detail)
		}
		if err := plan.Err(); err != nil {
			t.Fatal(err)
		}
		db.Close()
		db, err = openOrcaDatabase(path)
		if err != nil {
			t.Fatal(err)
		}
		for run := 0; run < 3; run++ {
			start := time.Now()
			rows, err := db.Query(query, args...)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var got []string
			for rows.Next() {
				var id, thread, turn, home string
				var at int64
				if err := rows.Scan(&id, &thread, &turn, &home, &at); err != nil {
					t.Fatal(err)
				}
				got = append(got, fmt.Sprint(id, thread, turn, home, at))
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s pass=%d elapsed=%v", version, run, time.Since(start))
			if baseline == nil {
				baseline = got
			}
			if len(got) != 4 || !reflect.DeepEqual(got, baseline) {
				t.Fatalf("mismatched rows %v", got)
			}
		}
		db.Close()
	}
}

func TestSettlementPageWrapAmbiguityAndDeadline(t *testing.T) {
	path := syntheticJournal(t, 96)
	firstSession := "00000000-0000-0000-0000-000000000000"
	rows, _, err := readCodexSettlements(t.Context(), path, 0, 63, "", firstSession, 1)
	if err != nil || len(rows) != 0 {
		t.Fatalf("settlement inside the Hook grace period allowed an older turn: rows=%d, err=%v", len(rows), err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO journal_items SELECT session_id,kind,lifecycle_state,turn_completed_at,'other',NULL,NULL FROM journal_items WHERE turn_completed_at=65`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	var after string
	seen := map[string]bool{}
	for page := 0; page < 10; page++ {
		rows, next, err := readCodexSettlements(ctx, path, 0, 96, after, "", 4)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.at == 65 || seen[row.orcaID] {
				t.Fatal(row)
			}
			seen[row.orcaID] = true
			one, _, err := readCodexSettlements(ctx, path, 0, 96, "", row.orcaID, 1)
			if err != nil || len(one) != 1 || one[0] != row {
				t.Fatal(one, err)
			}
		}
		after = next
		if next == "" {
			break
		}
	}
	if after != "" || len(seen) != 31 {
		t.Fatal(after, len(seen))
	}
	i := Integration{Enabled: alwaysEnabled}
	retry := codexObservation{done: make(map[codexSettlement]struct{})}
	visits := map[string]int{}
	first := ""
	failed := codexBindingRecovery{find: func(probe context.Context, _, session, _ string) (engine.ConfirmedBinding, error) {
		if _, ok := probe.Deadline(); !ok {
			t.Fatal("no per-session time bound")
		}
		if first == "" {
			first = session
		}
		visits[session]++
		if session == first {
			return engine.ConfirmedBinding{}, context.DeadlineExceeded
		}
		return engine.ConfirmedBinding{}, nil
	}}
	for range 16 {
		i.observeCodexSettlements(ctx, failed, &retry, path, 0, time.Now())
	}
	if len(visits) != 31 || retry.after != "" || len(retry.done) != 0 {
		t.Fatalf("unfair scan: %d sessions after=%q", len(visits), retry.after)
	}
	for id, n := range visits {
		if n != 2 {
			t.Fatalf("visits[%s]=%d", id, n)
		}
	}
	canceled, stop := context.WithCancel(ctx)
	interrupted := codexBindingRecovery{find: func(context.Context, string, string, string) (engine.ConfirmedBinding, error) {
		stop()
		return engine.ConfirmedBinding{}, context.DeadlineExceeded
	}}
	i.observeCodexSettlements(canceled, interrupted, &retry, path, 0, time.Now())
	if retry.after != "" {
		t.Fatal("parent cancellation advanced cursor")
	}
	broken := filepath.Join(t.TempDir(), "invalid.db")
	invalid, err := sql.Open("sqlite", broken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invalid.Exec("CREATE TABLE other(id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	invalid.Close()
	brokenPage := codexObservation{after: acpChat}
	i.observeCodexSettlements(ctx, failed, &brokenPage, broken, 0, time.Now())
	if brokenPage.after != acpChat {
		t.Fatal("page query error advanced cursor")
	}
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	state := codexObservation{after: acpChat}
	i.observeCodexSettlements(expired, codexBindingRecovery{}, &state, path, 0, time.Now())
	if state.after != acpChat || scanFailure(context.DeadlineExceeded) != "timeout" || scanFailure(errors.New("sqlite")) != "query" {
		t.Fatal(state)
	}
}
