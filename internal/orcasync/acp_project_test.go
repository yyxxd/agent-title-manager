package orcasync

import (
	"path/filepath"
	"testing"
)

func TestACPProjectRequiresLaunchAccountAndWorkspace(t *testing.T) {
	var r ordinaryChatRecord
	r.Provider = "antigravity"
	r.Location.WorkspaceKind, r.Workspace = "folder", "folder:project"
	home := registryAccount{"GEMINI_HOME", t.TempDir()}
	r.AccountHome, r.LaunchedAccount.AccountHome = home, &home
	r.LaunchedAccount.AccountID, r.LaunchedAccount.Fence = "local:account", 2
	want := r.acpProject("profile", "")
	if want == "" || r.acpProject("other", "") == want {
		t.Fatal("missing profile isolation")
	}
	other := r
	other.Link, other.SessionID, other.TitleRoot = "second", "another", "separate-slot"
	if other.acpProject("profile", "") != want {
		t.Fatal("session-local values leaked into project equality")
	}
	for _, mutate := range []func(*ordinaryChatRecord){
		func(p *ordinaryChatRecord) { p.Workspace = "folder:another" },
		func(p *ordinaryChatRecord) { p.LaunchedAccount.AccountID = "local:other" },
		func(p *ordinaryChatRecord) { p.LaunchedAccount.Fence++ },
		func(p *ordinaryChatRecord) {
			p.AccountHome.Path = t.TempDir()
			p.LaunchedAccount.AccountHome = &p.AccountHome
		},
	} {
		v := r
		mutate(&v)
		if key := v.acpProject("profile", ""); key == "" || key == want {
			t.Fatal("distinct launch accounts or projects collapsed")
		}
	}
	for _, mutate := range []func(*ordinaryChatRecord){
		func(p *ordinaryChatRecord) { p.Workspace = "" },
		func(p *ordinaryChatRecord) { p.LaunchedAccount.AccountID = "" },
		func(p *ordinaryChatRecord) { p.LaunchedAccount.AccountHome = nil },
		func(p *ordinaryChatRecord) { p.LaunchedAccount.Fence = 0 },
		func(p *ordinaryChatRecord) { p.AccountHome.Path = t.TempDir() },
	} {
		v := r
		mutate(&v)
		if v.acpProject("profile", "") != "" {
			t.Fatal("incomplete evidence created a project")
		}
	}
	const one, two = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	r.Location.WorkspaceKind, r.Workspace = "git-worktree", one+"::"+filepath.ToSlash(t.TempDir())
	if r.acpProject("profile", "") != "" || r.acpProject("profile", one) == "" || r.acpProject("profile", one) == r.acpProject("profile", two) {
		t.Fatal("worktree instance missing from key")
	}
}
