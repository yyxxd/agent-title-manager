package orcasync

import (
	"testing"
	"time"
)

func TestOrdinaryAutoNameRequiresContinuousBlankBirthAndFirstSettlement(t *testing.T) {
	now := time.Now()
	blank := ordinaryNameObservation{id: "chat", birth: "same-creation-scope", agent: "antigravity", createdAt: now.UnixMilli()}
	settled := blank
	settled.turns, settled.title, settled.link = 1, "temporary title", "new-native-link"
	for _, label := range []string{"continuous", "late", "gap", "manual", "rebound", "missed-first"} {
		t.Run(label, func(t *testing.T) {
			watch := &ordinaryNameWatch{}
			if label != "late" {
				watch.observe("host-generation", now, []ordinaryNameObservation{blank})
			}
			row, at := settled, now.Add(time.Second)
			switch label {
			case "gap":
				at = now.Add(30 * time.Second)
			case "manual":
				manual := blank
				manual.source = "user"
				watch.observe("host-generation", now.Add(time.Millisecond), []ordinaryNameObservation{manual})
			case "rebound":
				row.birth = "moved-scope"
			case "missed-first":
				row.turns = 2
			}
			watch.observe("host-generation", at, []ordinaryNameObservation{row})
			if got := watch.proves("host-generation", at, row); got != (label == "continuous") {
				t.Fatalf("unexpected automatic provenance: %t", got)
			}
			if watch.proves("other-host", at, row) {
				t.Fatal("automatic provenance survived a restart")
			}
		})
	}
}
