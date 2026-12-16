package orcasync

import (
	"database/sql"
	"strings"
	"testing"
)

func TestCodexSettlementUsesSessionIndex(t *testing.T) {
	db, err := sql.Open("sqlite", syntheticJournal(t, 96))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE INDEX journal_items_ordinal ON journal_items(session_id)"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, only string
		limit      int
	}{
		{name: "page", limit: 4},
		{name: "recheck", only: "00000000-0000-0000-0000-000000000000", limit: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query, args := codexSettlementSQL(0, 96, "", tc.only, tc.limit)
			rows, err := db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			lookups := 0
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(detail, "SCAN j") {
					t.Errorf("journal lookup scans all sessions: %s", detail)
				}
				if tc.only == "" && (strings.HasSuffix(detail, "FOR GROUP BY") || strings.HasSuffix(detail, "FOR ORDER BY")) {
					t.Errorf("page must consume sessions in index order before applying the limit: %s", detail)
				}
				if strings.Contains(detail, "SEARCH j USING INDEX journal_items_ordinal (session_id=?)") {
					lookups++
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if lookups != 2 {
				t.Errorf("want two indexed journal lookups, got %d", lookups)
			}
		})
	}
}
