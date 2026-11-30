package engine

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestRecordsReadPoolAndLargeHistory(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	now := e.now().UnixMilli()
	for i := 0; i < 2000; i++ {
		id := fmt.Sprintf("perf-%d", i)
		if _, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual) VALUES('codex',?,'r','title',0)`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.Exec(`INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated) VALUES(?,'codex',?,'r','base','title','kept','','',?,?)`, id, id, now-int64(i), now-int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	list := call[recordList](t, e, "records.list", listRequest{Limit: 50, Agent: "codex"})
	listMS := time.Since(start).Milliseconds()
	start = time.Now()
	counts := call[recordCounts](t, e, "records.counts", listRequest{Agent: "codex"})
	countsMS := time.Since(start).Milliseconds()
	if counts.Total != 2000 || len(list.Items) != 50 {
		t.Fatalf("counts=%+v list=%d", counts, len(list.Items))
	}
	t.Logf("records.list=%dms records.counts=%dms", listMS, countsMS)
	if got := call[recordList](t, e, "records.list", listRequest{Filter: "attention", Agent: "codex", Before: &recordCursor{Updated: 1, RowID: 1}}); got.Next != nil || len(got.Items) != 0 {
		t.Fatalf("empty page=%+v", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated) VALUES('held','codex','perf-0','held','base','title','kept','','',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	readDone := make(chan error, 1)
	go func() { _, err := e.recordCounts(ctx, listRequest{Agent: "codex"}); readDone <- err }()
	select {
	case err := <-readDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("read blocked by write")
	}
	_ = tx.Rollback()
}
