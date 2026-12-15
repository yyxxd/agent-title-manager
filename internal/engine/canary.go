package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/platform"
)

var ErrCanaryWriteBlocked = errors.New("canary write or side effect blocked")

type CanaryTarget struct {
	Agent, Entry, SourceScope, NativeScope, NativeID, OrcaID      string
	Revision, SourceRevision, Title, BeforeTitle, OrcaBeforeTitle string
	ProjectDir                                                    string
	Generation, CreatedAfter                                      int64
}

type canaryRun struct {
	target     CanaryTarget
	active     func() bool
	eventID    string
	stage      sync.Mutex
	revoked    atomic.Bool
	proof      func() CanaryWriteProof
	readNative func(context.Context) (string, error)
	orca       *CanaryOrcaWriter
	model      *CanaryModel
}

type CanaryWriteProof struct {
	SHA256    string `json:"sha256"`
	ExpiresAt int64  `json:"expiresAt"`
}

// SetCanaryProof is called before the dedicated pipe starts accepting requests.
func (e *Engine) SetCanaryProof(proof func() CanaryWriteProof) {
	if e.canary != nil {
		e.canary.proof = proof
	}
}

// SetCanaryNativeReadback installs independent physical verification before serving IPC.
func (e *Engine) SetCanaryNativeReadback(read func(context.Context) (string, error)) {
	if e.canary != nil {
		e.canary.readNative = read
	}
}

func (c *canaryRun) nativeTitleMatches(ctx context.Context, expected string) bool {
	if c.readNative == nil {
		return c.model == nil
	}
	got, err := c.readNative(ctx)
	return err == nil && got == expected
}

func (c *canaryRun) permitsRPC(method string) bool {
	switch method {
	case "event.submit":
		return c.model != nil
	case "session.observe", "records.sessions.list", "records.sessions.detail", "records.sources.health",
		"records.reconcile", "records.reconcile.status", "event.eligibility", "title.claim", "title.ack":
		return true
	default:
		return false
	}
}

func openCanaryDB(dir string) (*sql.DB, *os.File, error) {
	path := filepath.Join(dir, "engine.sqlite3")
	if !filepath.IsAbs(dir) {
		return nil, nil, ErrCanaryWriteBlocked
	}
	if !canaryDBFile(path, false) {
		return nil, nil, fmt.Errorf("%w: unsafe database file", ErrCanaryWriteBlocked)
	}
	for _, name := range []string{"engine.sqlite3-wal", "engine.sqlite3-shm", "engine.sqlite3-journal", "engine.lock"} {
		extra := filepath.Join(dir, name)
		if !canaryDBFile(extra, true) {
			return nil, nil, fmt.Errorf("%w: unsafe %s file", ErrCanaryWriteBlocked, name)
		}
	}
	lock, err := lockDirectory(filepath.Join(dir, "engine.lock"))
	if err != nil {
		return nil, nil, err
	}
	loc := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" {
		loc = "/" + loc
	}
	uri := (&url.URL{Scheme: "file", Path: loc, RawQuery: "mode=rw&_pragma=busy_timeout(2500)&_pragma=foreign_keys(1)"}).String()
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		lock.Close()
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	return db, lock, nil
}

func canaryDBFile(path string, optional bool) bool {
	info, err := os.Lstat(path)
	if optional && errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if !platform.UnredirectedPath(path, info) {
		// SQLite can unlink an optional sidecar between lstat and resolution.
		// A replacement that still exists must pass all checks on a later open.
		_, err := os.Lstat(path)
		return optional && errors.Is(err, os.ErrNotExist)
	}
	file, err := os.Open(path)
	if optional && errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	defer file.Close()
	actual, err := file.Stat()
	return err == nil && os.SameFile(info, actual) && platform.HasSingleFileLink(file)
}

// MigrateCanary only applies schema changes; it does not resume any old work.
func MigrateCanary(dir string, expected int) error {
	db, lock, err := openCanaryDB(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	defer db.Close()
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version != expected || version < 24 || version >= schemaVersion {
		return ErrCanaryWriteBlocked
	}
	return initializeSchema(db, false)
}

// OpenCanary does not migrate, resume queued work, or initialize providers.
func OpenCanary(dir string, target CanaryTarget, active func() bool, syncer func(context.Context, string, string, string) error) (*Engine, error) {
	db, lock, err := openCanaryDB(dir)
	if err != nil {
		return nil, err
	}
	var version int
	err = db.QueryRow("PRAGMA user_version").Scan(&version)
	if err != nil || version != schemaVersion {
		db.Close()
		lock.Close()
		return nil, fmt.Errorf("%w: expected migrated schema %d, got %d (%T)", ErrCanaryWriteBlocked, schemaVersion, version, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{db: db, lock: lock, ctx: ctx, cancel: cancel, syncer: syncer, dir: dir,
		canary: &canaryRun{target: target, active: active, eventID: "canary-" + rand.Text()}}
	return e, nil
}

func ValidCanaryTarget(t CanaryTarget) bool {
	s := SessionSource{t.Agent, t.Entry, t.SourceScope}
	return s.valid() && registrationScope.MatchString(t.NativeScope) && registrationID.MatchString(t.NativeID) &&
		(t.Entry == "native" && t.OrcaID == "" || t.Entry != "native" && registrationID.MatchString(t.OrcaID) && t.Title != t.OrcaBeforeTitle) &&
		t.Generation > 0 && t.CreatedAfter > 0 && t.Revision != "" && validString(t.Revision, 128) &&
		validString(t.SourceRevision, 128) &&
		validString(t.Title, 128) && strings.TrimSpace(t.Title) != "" && t.Title != t.BeforeTitle &&
		validString(t.BeforeTitle, 2048) && validString(t.OrcaBeforeTitle, 2048)
}

func (c *canaryRun) live() bool { return !c.revoked.Load() && c.active != nil && c.active() }

func (c *canaryRun) match(agent, id, scope string) bool {
	t := c.target
	return c.live() && t.Agent == agent && t.NativeID == id && t.NativeScope == scope
}

func (c *canaryRun) binding(ctx context.Context, q queryer) (bool, error) {
	t := c.target
	source := SessionSource{t.Agent, t.Entry, t.SourceScope}
	session := t.OrcaID
	if t.Entry == "native" {
		session = t.NativeID
	}
	revision := t.SourceRevision
	if revision == "" {
		revision = t.Revision
	}
	var valid bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_registry r
		JOIN session_registration_bindings b ON b.registry_id=r.id AND b.generation=r.generation
		WHERE r.source_id=? AND r.source_session=? AND r.generation=? AND r.verified=1 AND r.historical=0
		AND r.state='ready' AND r.revision=? AND r.first_seen>=? AND b.native_id=? AND b.scope=? AND b.ended_at IS NULL
		AND NOT EXISTS(SELECT 1 FROM session_registration_bindings history JOIN sessions s
			ON s.agent=r.agent AND s.session_id=history.native_id
			WHERE history.registry_id=r.id AND (s.manual<>0 OR s.protection_reason<>'')))`,
		source.id(), session, t.Generation, revision, t.CreatedAfter, t.NativeID, t.NativeScope).Scan(&valid)
	return valid, err
}

func (e *Engine) prepareCanaryClaim(ctx context.Context, p scopedClaimRequest) (string, error) {
	c := e.canary
	t := c.target
	if !c.match(p.Agent, p.SessionID, p.SourceScope) || p.Revision != t.Revision ||
		p.NativeWriteProtocol != 2 {
		return "disabled", nil
	}
	if c.model != nil {
		return c.modelClaimStatus(ctx, e.db, p)
	}
	if p.CurrentTitle != t.BeforeTitle && p.CurrentTitle != t.Title {
		c.revoked.Store(true)
		return "disabled", nil
	}
	c.stage.Lock()
	defer c.stage.Unlock()
	allowed, err := transact(ctx, e.db, func(tx *sql.Tx) (bool, error) {
		if ok, err := c.binding(ctx, tx); !ok || err != nil {
			return false, err
		}
		var own, prior bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE id=?1),
			EXISTS(SELECT 1 FROM sessions WHERE agent=?2 AND session_id=?3
				UNION ALL SELECT 1 FROM event_inbox WHERE agent=?2 AND session_id=?3
				UNION ALL SELECT 1 FROM title_operations WHERE agent=?2 AND session_id=?3
				UNION ALL SELECT 1 FROM ingress_observations WHERE agent=?2 AND session_id=?3)`,
			c.eventID, t.Agent, t.NativeID).Scan(&own, &prior); err != nil {
			return false, err
		}
		if own {
			return p.ID == "" || p.ID == c.eventID, nil
		}
		if prior || p.ID != "" || p.WriteToken != "" || p.CurrentTitle != t.BeforeTitle || !c.live() {
			return false, nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id,session_kind)
			VALUES(?,?,?,?,0,?,?)`, t.Agent, t.NativeID, t.Revision, t.BeforeTitle, t.OrcaID, t.Entry); err != nil {
			return false, err
		}
		if err := advanceObservation(ctx, tx, t.Agent, t.NativeID, t.NativeScope); err != nil {
			return false, err
		}
		var orcaBase any
		if t.OrcaID != "" {
			orcaBase = t.OrcaBeforeTitle
		}
		now := time.Now().UnixMilli()
		_, err := tx.ExecContext(ctx, `INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_base,orca_origin,created,updated)
			VALUES(?,?,?,?,?,?,'candidate',?,?,'auto',?,?)`, c.eventID, t.Agent, t.NativeID, t.Revision, t.BeforeTitle, t.Title, t.OrcaID, orcaBase, now, now)
		return err == nil, err
	})
	if !allowed || err != nil {
		return "disabled", err
	}
	return "", nil
}

// PumpCanarySync is explicit and may process only the candidate staged in this process.
func (e *Engine) PumpCanarySync() {
	if e.canary == nil || e.syncer == nil {
		return
	}
	e.wg.Go(func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-e.ctx.Done():
				return
			case <-ticker.C:
				if e.canary.live() {
					_, _ = e.processSync()
				}
			}
		}
	})
}
