package orcasync

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

//go:embed codex-title.mjs
var codexTitleScript string

const codexHookGrace = 8 * time.Second
const codexPageSize = 4

type codexSettlement struct {
	orcaID, nativeID, revision, account string
	at                                  int64
}

type codexObservation struct {
	after  string
	done   map[codexSettlement]struct{}
	probes map[codexSettlement]settlementProbe
}

type settlementProbe struct {
	due      time.Time
	failures int
}

// Always look for committed receipts. Only throttle the costly attempt to
// recover missing submissions, scoped to this exact account and turn.
func (o *codexObservation) withProbeBudget(recover codexBindingRecovery, now time.Time) codexBindingRecovery {
	submit := recover.submit
	if submit == nil {
		return recover
	}
	if o.probes == nil {
		o.probes = make(map[codexSettlement]settlementProbe)
	}
	recover.submit = func(ctx context.Context, row codexSettlement) error {
		probe := o.probes[row]
		if now.Before(probe.due) {
			return errCodexAckPending
		}
		err := submit(ctx, row)
		if _, known := o.probes[row]; !known && len(o.probes) >= 256 {
			var victim codexSettlement
			var due time.Time
			for k, next := range o.probes {
				if due.IsZero() || next.due.Before(due) {
					victim, due = k, next.due
				}
			}
			delete(o.probes, victim)
		}
		probe.due = now.Add((3 * time.Second) << probe.failures)
		probe.failures = min(probe.failures+1, 5)
		o.probes[row] = probe
		return err
	}
	return recover
}

var errCodexProtected = errors.New("该回合的 Orca 标题已有所有者")
var errCodexAckPending = errors.New("等待 Codex 原生回执")

type codexBindingRecovery struct {
	find      func(context.Context, string, string, string) (engine.ConfirmedBinding, error)
	attachBot func(context.Context, engine.ConfirmedBinding, string) (bool, error)
	attach    func(context.Context, engine.ConfirmedBinding) error
	read      func(context.Context, codexSettlement) (string, error)
	current   func(context.Context, codexSettlement) (bool, error)
	submit    func(context.Context, codexSettlement) error
}

func (i *Integration) RunCodexObserver(parent context.Context, dir string, node NodeCommand, core *engine.Engine) error {
	recover := codexBindingRecovery{
		find: core.UnboundAppliedTitle, attach: core.AttachBinding, attachBot: core.AttachUnnamedCodexBot,
		read: func(ctx context.Context, row codexSettlement) (string, error) {
			return readCodexTitle(ctx, dir, node, row)
		},
	}
	if !i.Active(parent, "codex") {
		return nil
	}
	ctx, cancel := i.operation(parent, "codex")
	defer cancel()
	path := orcaDatabase()
	cursor, err := openSettlementCursor(i.ObserverProfile, "codex", path, time.Now())
	if err != nil {
		return err
	}
	recover.current = func(ctx context.Context, row codexSettlement) (bool, error) {
		page, _, err := readCodexSettlements(ctx, path, cursor.start, time.Now().Add(-codexHookGrace).UnixMilli(), "", row.orcaID, 1)
		return err == nil && len(page) == 1 && page[0] == row, err
	}
	recover.submit = func(ctx context.Context, row codexSettlement) error {
		return i.restoreCodexOrcaTurn(ctx, core, dir, node, recover.current, row)
	}
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	observed := codexObservation{after: cursor.after, done: make(map[codexSettlement]struct{})}
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-tick.C:
			i.observeCodexSettlements(ctx, recover, &observed, path, cursor.start, now)
			if err := cursor.advance(observed.after); err != nil {
				log.Print("Orca Codex settlement checkpoint could not be saved")
			}
		}
	}
}

func (i *Integration) observeCodexSettlements(ctx context.Context, recover codexBindingRecovery,
	observed *codexObservation, path string, since int64, now time.Time) {
	rows, next, err := readCodexSettlements(ctx, path, since, now.Add(-codexHookGrace).UnixMilli(), observed.after, "", codexPageSize)
	if err != nil {
		if ctx.Err() == nil && scanFailure(err) == "query" {
			log.Printf("Orca Codex settlement scan failed: %T", err)
		}
		return
	}
	recover = observed.withProbeBudget(recover, now)
	for _, row := range rows {
		if _, done := observed.done[row]; done || !i.Active(ctx, "codex") {
			continue
		}
		// A slow session gets one attempt per sweep. Its deadline must not
		// prevent later sessions from being visited or checkpointed.
		probe, cancel := context.WithTimeout(ctx, 24*time.Second)
		done, err := i.recoverCodexBinding(probe, recover, row)
		timedOut := errors.Is(probe.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if timedOut {
			continue
		}
		if err != nil && !errors.Is(err, errCodexAckPending) {
			log.Print("Orca Codex settlement still needs verification")
		}
		if done {
			if len(observed.done) >= 256 {
				clear(observed.done)
			}
			delete(observed.probes, row)
			observed.done[row] = struct{}{}
		}
	}
	if ctx.Err() == nil {
		observed.after = next
	}
}

func readCodexSettlements(ctx context.Context, path string, since, before int64, after, only string, limit int) (page []codexSettlement, cursor string, scanErr error) {
	if before < since {
		return nil, "", nil
	}
	db, err := openOrcaDatabase(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	defer db.Close()
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	defer func() {
		if scanErr != nil && parent.Err() == nil {
			if ctx.Err() != nil {
				scanErr = ctx.Err()
			}
			if scanFailure(scanErr) == "timeout" {
				if only != "" {
					log.Print("Orca Codex settlement recheck timed out after 500ms")
				} else {
					log.Print("Orca Codex settlement page timed out after 500ms")
				}
			}
		}
	}()
	query, args := codexSettlementSQL(since, before, after, only, limit)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var result []codexSettlement
	count, next := 0, ""
	for rows.Next() {
		var r codexSettlement
		var native, revision, account sql.NullString
		if err := rows.Scan(&r.orcaID, &native, &revision, &account, &r.at); err != nil {
			return nil, "", err
		}
		count++
		if count == limit {
			next = r.orcaID
		}
		if nativeID.MatchString(r.orcaID) && nativeID.MatchString(native.String) && sessionID.MatchString(revision.String) &&
			filepath.IsAbs(account.String) {
			r.nativeID, r.revision, r.account = native.String, revision.String, account.String
			result = append(result, r)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	return result, next, nil
}

func (i *Integration) recoverCodexBinding(ctx context.Context, recover codexBindingRecovery, row codexSettlement) (bool, error) {
	applied, err := recover.find(ctx, "codex", row.nativeID, row.revision)
	if err != nil {
		return false, err
	}
	if applied.ID == "" {
		if recover.submit != nil {
			if err := recover.submit(ctx, row); err != nil {
				if errors.Is(err, errCodexProtected) {
					return true, nil
				}
				return false, err
			}
		}
		return false, errCodexAckPending
	}
	if applied.SourceScope != "" && applied.SourceScope != nativeScopeDigest(row.account) {
		return true, nil
	}
	if recover.current != nil && applied.SourceScope == "" {
		return true, nil
	}
	info, err := os.Lstat(row.account)
	if err != nil || !info.IsDir() || !unredirectedPath(row.account, info) {
		return false, errors.New("无法确认 Codex 回合的账户目录")
	}
	title, err := recover.read(ctx, row)
	if err != nil || !i.Active(ctx, "codex") {
		return false, err
	}
	if title != applied.NativeTitle {
		return true, nil
	}
	probe := context.WithValue(ctx, botObservationKey{}, row.orcaID)
	bound, ok := i.resolve(probe, "codex", row.nativeID, row.nativeID, row.orcaID, "chat", []time.Duration{0})
	if !ok {
		return false, errors.New("无法确认 Codex 回合的 Orca 绑定")
	}
	if recover.current != nil {
		current, err := recover.current(ctx, row)
		if !current || err != nil {
			return false, err
		}
	}
	applied.OrcaID, applied.OrcaTitle, applied.Origin = bound.ID, bound.Title, bound.Origin
	applied.NativeHandle, applied.Kind, applied.ReadbackOnly = bound.Handle, bound.Kind, true
	if bound.unnamedBot {
		if recover.attachBot == nil || recover.current == nil || bound.Origin != titleAuto || bound.TargetIdentity == "" || bound.Kind != "bot" || bound.Surface != "chat" {
			return false, ErrUnavailable
		}
		target := endpointDigest(bound.location, "codex", row.nativeID, bound.Handle, applied.SourceScope, applied.SourceScope)
		return recover.attachBot(ctx, applied, target)
	}
	err = recover.attach(ctx, applied)
	return err == nil, err
}

func readCodexTitle(ctx context.Context, dir string, node NodeCommand, row codexSettlement) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd, err := node(ctx, "--input-type=module", "-e", codexTitleScript, dir, row.account, row.nativeID)
	if err != nil {
		return "", err
	}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	var title *string
	if len(out) > 8192 || json.Unmarshal(out, &title) != nil || title == nil {
		return "", errors.New("Codex 原生标题读回无效")
	}
	return *title, nil
}
