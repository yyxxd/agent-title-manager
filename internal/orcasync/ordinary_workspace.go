package orcasync

import (
	"context"
	"path/filepath"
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
func (p *authenticatedOrcaPipe) verifyWorkspace(ctx context.Context, r ordinaryChatRecord) (string, error) {
	if r.Location.WorkspaceKind == "folder" {
		return r.physicalID(), p.verifyFolder(ctx, r.Workspace)
	}
	var reply struct{ Worktree worktreeProof }
	if err := p.call(ctx, "worktree.show", map[string]string{"worktree": "id:" + r.Workspace}, true, &reply); err != nil {
		return "", err
	}
	if !reply.Worktree.matches(r.Workspace) {
		return "", ErrUnverifiedOrcaPeer
	}
	return engine.DigestTitle(r.physicalID() + "\x00" + reply.Worktree.InstanceID), nil
}
