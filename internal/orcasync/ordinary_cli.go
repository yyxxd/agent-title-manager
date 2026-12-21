package orcasync

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// CLI 只接收显式本机选择器。启动命令与等待回复分离，发送锁不覆盖等待时间。
type cliWait func() ([]byte, error)
type cliPermit func(func() error) error
type ordinaryCLI struct {
	run   runCLI
	start func(context.Context, cliPermit, ...string) (cliWait, error)
}

// 观察器与写入共用已验证的 CLI 宿主身份，不共享私有连接或会话快照。
func shareCLIHost(open func(context.Context) (*authenticatedOrcaPipe, error)) func(context.Context) (*authenticatedOrcaPipe, error) {
	gate := make(chan struct{}, 1)
	var cached *authenticatedOrcaPipe
	return func(ctx context.Context) (*authenticatedOrcaPipe, error) {
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if cached != nil && cached.current() {
			return cached, nil
		}
		cached = nil
		p, err := open(ctx)
		if err == nil && p != nil && p.cli != nil {
			cached = p
		}
		return p, err
	}
}

func cliResult(raw []byte, runtime string, result any) error {
	var frame struct {
		OK     bool
		Meta   struct{ RuntimeID string } `json:"_meta"`
		Result json.RawMessage
	}
	if runtime == "" || json.Unmarshal(raw, &frame) != nil || !frame.OK || frame.Meta.RuntimeID != runtime || json.Unmarshal(frame.Result, result) != nil {
		return ErrUnconfirmed
	}
	return nil
}

func (p *authenticatedOrcaPipe) renameCLI(ctx context.Context, id, title string, send func(func() error) error) (string, error) {
	if !validACPDomainID(id) || !validTitle(title) || p.source.RuntimeID == "" {
		return "", ErrSkipped
	}
	if ctx.Err() != nil || !p.current() {
		return "", ErrUnverifiedOrcaPeer
	}
	permit := func(resume func() error) error {
		if ctx.Err() != nil || !p.current() {
			return ErrUnverifiedOrcaPeer
		}
		if send == nil {
			return resume()
		}
		return send(func() error {
			if ctx.Err() != nil || !p.current() {
				return ErrUnverifiedOrcaPeer
			}
			return resume()
		})
	}
	wait, err := p.cli.start(ctx, permit, "chat", "rename", "--session", id, "--name", title, "--environment", "local", "--json")
	if err != nil {
		return "", err
	}
	if wait == nil {
		return "", ErrUnconfirmed
	}
	raw, err := wait()
	var reply struct {
		Applied bool
		Name    string
	}
	if err != nil || !p.current() || cliResult(raw, p.source.RuntimeID, &reply) != nil || !reply.Applied || reply.Name != title {
		return "", errors.Join(ErrUnconfirmed, engine.ErrSyncReadPending)
	}
	return "", nil
}

func (p *authenticatedOrcaPipe) cliWorkspace(ctx context.Context, r ordinaryChatRecord) (worktreeProof, error) {
	var reply struct{ Worktree worktreeProof }
	if !validOrdinaryWorkspace(r.Location.WorkspaceKind, r.Workspace) || !p.current() {
		return worktreeProof{}, ErrUnverifiedOrcaPeer
	}
	selector := "id:" + r.Workspace
	if r.Location.WorkspaceKind == "folder" {
		selector = r.Workspace
	}
	raw, err := p.cli.run(ctx, "worktree", "show", "--worktree", selector, "--environment", "local", "--json")
	if err != nil {
		return worktreeProof{}, ErrUnavailable
	}
	if cliResult(raw, p.source.RuntimeID, &reply) != nil || !p.current() || reply.Worktree.ID != r.Workspace || reply.Worktree.HostID != "local" {
		return worktreeProof{}, ErrUnverifiedOrcaPeer
	}
	return reply.Worktree, nil
}
