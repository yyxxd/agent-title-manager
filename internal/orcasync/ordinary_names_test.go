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

func TestOrdinaryAGYProviderTitleRequiresFirstRoundProjection(t *testing.T) {
	now := time.Now()
	blank := ordinaryNameObservation{id: "chat", birth: "same-generation", agent: "antigravity", createdAt: now.UnixMilli()}
	first := blank
	first.turns, first.title, first.link = 1, "temporary title", "native-link"
	first.providerID, first.providerTitle, first.providerPresent = "ec7dd692-d157-4ea0-a33a-624ee97fabd2", first.title, true
	for _, name := range []string{"first-round", "missing", "late", "already-present", "manual", "changed", "gap"} {
		t.Run(name, func(t *testing.T) {
			start, observed := blank, first
			at := now.Add(time.Second)
			switch name {
			case "missing", "late":
				observed.providerID, observed.providerTitle, observed.providerPresent = "", "", false
			case "already-present":
				start.providerID, start.providerTitle, start.providerPresent = first.providerID, first.providerTitle, true
			case "manual":
				observed.source = "user"
			case "gap":
				at = now.Add(3 * time.Second)
			}
			watch := &ordinaryNameWatch{}
			watch.observe("host", now, []ordinaryNameObservation{start})
			watch.observe("host", at, []ordinaryNameObservation{observed})
			if name == "late" {
				observed = first
			}
			if name == "changed" {
				observed.providerTitle = "different native title"
			}
			observed.turns = 2
			at = at.Add(time.Second)
			watch.observe("host", at, []ordinaryNameObservation{observed})
			_, proven := watch.proof("host", at, observed)
			if proven != (name == "first-round") {
				t.Fatalf("unexpected provider provenance: %t", proven)
			}
		})
	}
}
