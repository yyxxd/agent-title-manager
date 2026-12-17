package orcasync

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"time"
)

var ErrUnverifiedOrcaPeer = errors.New("Orca 本地连接身份未经核验")

type orcaSource struct {
	RuntimeID string `json:"runtimeId"`
	SourceID  string `json:"sourceId"`
}

type authenticatedOrcaPipe struct {
	conn        net.Conn
	reader      *bufio.Scanner
	source      orcaSource
	incarnation string
	startedAt   int64
	auth        string
	current     func() bool
}

func authenticateOrcaPipe(ctx context.Context, conn net.Conn, source orcaSource, auth string, current func() bool) (*authenticatedOrcaPipe, error) {
	reader := bufio.NewScanner(conn)
	reader.Buffer(make([]byte, 4096), 1<<20)
	p := &authenticatedOrcaPipe{conn: conn, reader: reader, source: source, auth: auth, current: current}
	var status struct {
		RuntimeID      string
		HostDescriptor struct{ InstallationID string }
	}
	if source.RuntimeID == "" || source.SourceID == "" || auth == "" || len(auth) > 4096 ||
		p.read(ctx, "status.get", struct{}{}, false, &status) != nil ||
		status.RuntimeID != source.RuntimeID || status.HostDescriptor.InstallationID != source.SourceID {
		p.close()
		return nil, ErrUnverifiedOrcaPeer
	}
	return p, nil
}

func (p *authenticatedOrcaPipe) close() {
	p.auth = ""
	p.conn.Close()
}

func (p *authenticatedOrcaPipe) listWorktrees(ctx context.Context) error {
	var result struct{ Worktrees []json.RawMessage }
	return p.read(ctx, "worktree.list", map[string]int{"limit": 1}, true, &result)
}

func (p *authenticatedOrcaPipe) read(ctx context.Context, method string, params any, guarded bool, dest any) error {
	if method != "status.get" && method != "worktree.list" ||
		guarded != (method == "worktree.list") {
		return ErrUnverifiedOrcaPeer
	}
	return p.call(ctx, method, params, guarded, dest)
}

func (p *authenticatedOrcaPipe) call(ctx context.Context, method string, params any, guarded bool, dest any) error {
	_, err := p.callWithFrame(ctx, method, params, guarded, dest, nil)
	return err
}

func (p *authenticatedOrcaPipe) callWithFrame(ctx context.Context, method string, params any, guarded bool, dest any, send func(func() error) error) (string, error) {
	if ctx.Err() != nil || !p.current() {
		return "", ErrUnverifiedOrcaPeer
	}
	stop := context.AfterFunc(ctx, func() { p.conn.Close() })
	defer stop()
	req := struct {
		ID                    string      `json:"id"`
		AuthToken             string      `json:"authToken"`
		Method                string      `json:"method"`
		Params                any         `json:"params"`
		ExpectedRuntimeSource *orcaSource `json:"expectedRuntimeSource,omitempty"`
	}{ID: rand.Text(), AuthToken: p.auth, Method: method, Params: params}
	if guarded {
		req.ExpectedRuntimeSource = &p.source
	}
	writeFrame := func() error {
		if ctx.Err() != nil || !p.current() {
			return ErrUnverifiedOrcaPeer
		}
		// 条件发送前的双端重读可能用满最初的 I/O 窗口。发送时重计管道
		// 读写期限，但不能超出本次请求的总预算。
		deadline := time.Now().Add(5 * time.Second)
		if sooner, ok := ctx.Deadline(); ok && sooner.Before(deadline) {
			deadline = sooner
		}
		if p.conn.SetDeadline(deadline) != nil {
			return ErrUnavailable
		}
		if json.NewEncoder(p.conn).Encode(req) != nil {
			return ErrUnavailable
		}
		return nil
	}
	if send == nil {
		send = func(write func() error) error { return write() }
	}
	if err := send(writeFrame); err != nil {
		return "", err
	}
	for range 24 {
		if !p.reader.Scan() {
			return "", ErrUnavailable
		}
		var reply struct {
			ID     string
			OK     bool
			Result json.RawMessage
		}
		if json.Unmarshal(p.reader.Bytes(), &reply) != nil {
			return "", ErrUnverifiedOrcaPeer
		}
		if reply.ID == req.ID {
			if !reply.OK || json.Unmarshal(reply.Result, dest) != nil {
				return "", ErrUnverifiedOrcaPeer
			}
			return req.ID, nil
		}
	}
	return "", ErrUnverifiedOrcaPeer
}
