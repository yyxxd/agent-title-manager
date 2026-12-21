package orcasync

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func validOrdinaryWorkspace(kind, workspace string) bool {
	if kind == "folder" {
		return ordinaryFolderID(workspace) != ""
	}
	repo, path, ok := strings.Cut(workspace, "::")
	return kind == "git-worktree" && ok && nativeID.MatchString(repo) && filepath.IsAbs(path) &&
		!strings.HasPrefix(path, "//") && !strings.HasPrefix(path, `\\`) && filepath.ToSlash(filepath.Clean(path)) == path
}

type worktreeProof struct {
	ID, RepoID, Path, HostID, InstanceID string
	Identity                             struct{ Key, ExecutionHostID, InstanceID string }
}

func (w worktreeProof) matches(workspace string) bool {
	return w.ID == workspace && w.HostID == "local" && nativeID.MatchString(w.InstanceID) &&
		w.RepoID+"::"+w.Path == workspace && w.Identity.ExecutionHostID == "local" && w.Identity.InstanceID == w.InstanceID &&
		w.Identity.Key == "wt2:local:"+w.InstanceID
}

// 路径可被删除后重新使用，写入目标还必须包含宿主返回的工作树实例。
func (p *authenticatedOrcaPipe) verifyWorkspace(ctx context.Context, r ordinaryChatRecord) (string, string, error) {
	var reply struct{ Worktree worktreeProof }
	if p.cli != nil {
		w, err := p.cliWorkspace(ctx, r)
		if err != nil {
			return "", "", err
		}
		if r.Location.WorkspaceKind == "folder" {
			return r.physicalID(), "", nil
		}
		reply.Worktree = w
	} else if r.Location.WorkspaceKind == "folder" {
		return r.physicalID(), "", p.verifyFolder(ctx, r.Workspace)
	} else if err := p.call(ctx, "worktree.show", map[string]string{"worktree": "id:" + r.Workspace}, true, &reply); err != nil {
		return "", "", err
	}
	if !reply.Worktree.matches(r.Workspace) {
		return "", "", ErrUnverifiedOrcaPeer
	}
	return engine.DigestTitle(r.physicalID() + "\x00" + reply.Worktree.InstanceID), reply.Worktree.InstanceID, nil
}

// AGY 的原生范围包含独立会话槽。仅在管道核验工作区后，用同一宿主、
// 启动账户及工作区的摘要查重，不把它作为读写会话的范围。
func (r ordinaryChatRecord) acpProject(profile, instance string) string {
	launch := r.LaunchedAccount
	if r.Provider != "antigravity" || profile == "" || r.AccountHome.Variable != "GEMINI_HOME" ||
		launch.AccountHome == nil || *launch.AccountHome != r.AccountHome || launch.Fence <= 0 ||
		launch.AccountID == "" || len(launch.AccountID) > 256 || strings.ContainsRune(launch.AccountID, 0) ||
		!validOrdinaryWorkspace(r.Location.WorkspaceKind, r.Workspace) ||
		r.Location.WorkspaceKind == "git-worktree" && !nativeID.MatchString(instance) {
		return ""
	}
	account := nativeScopeDigest(r.AccountHome.Path)
	if account == "" {
		return ""
	}
	return engine.DigestTitle(strings.Join([]string{profile, account, launch.AccountID, strconv.FormatInt(launch.Fence, 10),
		r.Location.WorkspaceKind, r.Workspace, instance}, "\x00"))
}
