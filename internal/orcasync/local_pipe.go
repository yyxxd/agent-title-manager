package orcasync

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"
)

var ErrUnverifiedOrcaPeer = errors.New("Orca 本地连接身份未经核验")

var ErrOrcaRelease = fmt.Errorf("%w: unsupported release", ErrUnverifiedOrcaPeer)
var ErrOrcaCapability = fmt.Errorf("%w: required capability unavailable", ErrUnverifiedOrcaPeer)

type orcaSource struct {
	RuntimeID string `json:"runtimeId"`
	SourceID  string `json:"sourceId"`
}

type authenticatedOrcaPipe struct {
	cli          *ordinaryCLI
	capabilities []string
	conn         net.Conn
	reader       *bufio.Scanner
	source       orcaSource
	incarnation  string
	startedAt    int64
	auth         string
	current      func() bool
}

func authenticateOrcaPipe(ctx context.Context, conn net.Conn, source orcaSource, auth string, current func() bool) (*authenticatedOrcaPipe, error) {
	reader := bufio.NewScanner(conn)
	reader.Buffer(make([]byte, 4096), 1<<20)
	p := &authenticatedOrcaPipe{conn: conn, reader: reader, source: source, auth: auth, current: current}
	var status struct {
		Capabilities   []string
		RuntimeID      string
		HostDescriptor struct{ InstallationID string }
	}
	if source.RuntimeID == "" || source.SourceID == "" || auth == "" || len(auth) > 4096 ||
		p.read(ctx, "status.get", struct{}{}, false, &status) != nil ||
		status.RuntimeID != source.RuntimeID || status.HostDescriptor.InstallationID != source.SourceID {
		p.close()
		return nil, ErrUnverifiedOrcaPeer
	}
	p.capabilities = status.Capabilities
	return p, nil
}

func (p *authenticatedOrcaPipe) close() {
	if p.cli != nil {
		return
	}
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
	if p.cli != nil || ctx.Err() != nil || !p.current() {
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
	// 双端重读完成后重计管道期限。此时还未取得发送锁，也未登记已经发帧。
	deadline := time.Now().Add(5 * time.Second)
	if sooner, ok := ctx.Deadline(); ok && sooner.Before(deadline) {
		deadline = sooner
	}
	if p.conn.SetDeadline(deadline) != nil {
		return "", ErrUnavailable
	}
	writeFrame := func() error {
		if ctx.Err() != nil || !p.current() {
			return ErrUnverifiedOrcaPeer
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
