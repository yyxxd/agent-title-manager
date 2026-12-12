package orcasync

import (
	"bufio"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed acp-observer.mjs
var acpObserver string

//go:embed acp-rpc.mjs
var acpRPC string

const acpBindingTimeout = 15 * time.Second

type NodeCommand func(context.Context, ...string) (*exec.Cmd, error)
type Handler func(context.Context, string, json.RawMessage) (any, error)

func (i *Integration) RunACPObserver(ctx context.Context, dir string, node NodeCommand, engine Handler) error {
	if !i.Active(ctx, "antigravity") {
		return nil
	}
	db := orcaDatabase()
	if db == "" {
		return errors.New("无法定位 Orca 配置目录")
	}
	ctx, cancel := i.operation(ctx, "antigravity")
	defer cancel()
	cursor, err := openSettlementCursor(i.ObserverProfile, "acp", db, time.Now())
	if err != nil {
		return err
	}
	cmd, err := node(ctx, "--input-type=module", "-e", acpRPC+"\n"+acpObserver, dir, strconv.FormatInt(cursor.start, 10), cursor.after)
	if err != nil {
		return err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), 256*1024)
	send := json.NewEncoder(stdin)
	var loopErr error
	for scanner.Scan() {
		if loopErr = i.acpRequest(ctx, scanner.Bytes(), send, engine, &cursor); loopErr != nil {
			cancel()
			break
		}
	}
	return errors.Join(loopErr, scanner.Err(), cmd.Wait())
}

func (i *Integration) acpRequest(ctx context.Context, wire []byte, send *json.Encoder, engine Handler, cursor *settlementCursor) error {
	var msg struct {
		ID     int                        `json:"id"`
		OrcaID string                     `json:"orcaSessionId"`
		Method string                     `json:"method"`
		Params map[string]json.RawMessage `json:"params"`
	}
	if json.Unmarshal(wire, &msg) != nil || msg.ID < 1 {
		return errors.New("Orca Chat 观察器请求无效")
	}
	var result any
	var err error
	if msg.Method == "settlements.page" {
		var q settlementQuery
		wire, marshalErr := json.Marshal(msg.Params)
		if marshalErr != nil || json.Unmarshal(wire, &q) != nil || q.Since < 0 || q.Limit < 1 || q.Limit > 4 ||
			len(q.After) > 256 || q.Only != "" && !nativeID.MatchString(q.Only) {
			return errors.New("invalid settlement page")
		}
		q.Since = max(q.Since, cursor.start)
		page, readErr := i.readACPSettlementPage(ctx, q)
		if readErr == nil && q.Only == "" {
			if saveErr := cursor.advance(page.Next); saveErr != nil {
				log.Print("Orca ACP settlement checkpoint could not be saved")
			}
		}
		result, err = page, readErr
	} else if msg.Method == "settlements.list" {
		var since int64
		if json.Unmarshal(msg.Params["since"], &since) != nil {
			return errors.New("Orca Chat 观察器时间范围无效")
		}
		result, err = i.readACPSettlements(ctx, since)
	} else if nativeID.MatchString(msg.OrcaID) {
		result, err = i.handleACP(ctx, msg.OrcaID, msg.Method, msg.Params, engine)
	} else {
		return errors.New("Orca Chat 观察器会话 ID 无效")
	}
	reply := map[string]any{"id": msg.ID, "result": result}
	if err != nil {
		reply["error"] = err.Error()
	}
	return send.Encode(reply)
}

func acpRoot(ctx context.Context, id, session string) (string, error) {
	id = strings.TrimPrefix(id, idPrefix)
	if !nativeID.MatchString(id) || !nativeID.MatchString(session) {
		return "", ErrNativePending
	}
	path := orcaDatabase()
	db, err := openOrcaDatabase(path)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var account string
	err = db.QueryRowContext(ctx, `
		SELECT json_extract(record_json, '$.accountHome.path')
		FROM agent_session_records
		WHERE session_id = ? AND json_extract(record_json, '$.sessionId') = session_id
		  AND json_extract(record_json, '$.schemaVersion') = 2
		  AND json_extract(record_json, '$.provider') = 'antigravity'
		  AND json_extract(record_json, '$.location.executionHostId') = 'local'
		  AND json_extract(record_json, '$.accountHome.variable') = 'GEMINI_HOME'
		  AND json_extract(record_json, '$.providerHandleChain[#-1].handle.transport') = 'acp'
		  AND json_extract(record_json, '$.providerHandleChain[#-1].handle.agent') = 'antigravity'
		  AND json_extract(record_json, '$.providerHandleChain[#-1].handle.nativeId') = ?`, id, session).Scan(&account)
	if err != nil {
		return "", err
	}
	return acpAccountRoot(path, account)
}

func acpAccountRoot(database, account string) (string, error) {
	if !filepath.IsAbs(account) {
		return "", ErrNativePending
	}
	legacy := filepath.Join(filepath.Dir(database), "antigravity-chat")
	root := filepath.Join(account, "antigravity-cli")
	if samePath(account, legacy) {
		root = filepath.Join(legacy, "antigravity-acp")
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || !unredirectedPath(root, info) {
		return "", fmt.Errorf("%w: 无法确认 Antigravity 账户目录", ErrNativePending)
	}
	return root, nil
}

type settlement struct {
	Orca   string `json:"orca"`
	Native string `json:"native"`
	Root   string `json:"root"`
	At     int64  `json:"at"`
}

type settlementQuery struct {
	Since int64
	After string
	Only  string
	Limit int
}

type settlementPage struct {
	Rows []settlement `json:"rows"`
	Next string       `json:"next"`
}

func (i *Integration) readACPSettlements(ctx context.Context, since int64) ([]settlement, error) {
	page, err := i.readACPSettlementPage(ctx, settlementQuery{Since: max(since, time.Now().Add(-5*time.Minute).UnixMilli()), Limit: 64})
	return page.Rows, err
}

func (i *Integration) readACPSettlementPage(ctx context.Context, q settlementQuery) (settlementPage, error) {
	result := settlementPage{Rows: []settlement{}}
	if !i.Active(ctx, "antigravity") {
		return result, ErrSkipped
	}
	path := orcaDatabase()
	db, err := openOrcaDatabase(path)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	rows, err := db.QueryContext(ctx, `
		SELECT session_id, json_extract(record_json, '$.providerHandleChain[#-1].handle.nativeId'),
		       json_extract(record_json, '$.lastTurn.at'), json_extract(record_json, '$.accountHome.path'),
		       coalesce(json_extract(record_json, '$.conversationName'), ''), coalesce(json_extract(record_json, '$.conversationNameSource'), '')
		FROM agent_session_records
		WHERE CASE WHEN json_valid(record_json) THEN (
		  json_extract(record_json, '$.schemaVersion') = 2
		  AND json_extract(record_json, '$.sessionId') = session_id
		  AND json_extract(record_json, '$.provider') = 'antigravity'
		  AND json_extract(record_json, '$.location.executionHostId') = 'local'
		  AND json_extract(record_json, '$.accountHome.variable') = 'GEMINI_HOME'
		  AND json_extract(record_json, '$.providerHandleChain[#-1].handle.transport') = 'acp'
		  AND json_extract(record_json, '$.providerHandleChain[#-1].handle.agent') = 'antigravity'
		  AND json_extract(record_json, '$.lastTurn.state') = 'settled'
		  AND json_extract(record_json, '$.lastTurn.outcome') = 'success'
		  AND json_type(record_json, '$.lastTurn.at') = 'integer'
		  AND json_extract(record_json, '$.lastTurn.at') > ?
		) ELSE 0 END
		  AND session_id COLLATE BINARY > ? AND (? = '' OR session_id = ?)
		  AND length(session_id)=36 AND session_id NOT GLOB '*[^a-fA-F0-9-]*'
		ORDER BY session_id COLLATE BINARY LIMIT ?`, q.Since, q.After, q.Only, q.Only, q.Limit)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var item settlement
		var native, account, name, source sql.NullString
		if err := rows.Scan(&item.Orca, &native, &item.At, &account, &name, &source); err != nil {
			return result, err
		}
		count++
		if count == q.Limit {
			result.Next = item.Orca
		}
		if !nativeID.MatchString(item.Orca) || !nativeID.MatchString(native.String) {
			continue
		}
		if source.String == "user" {
			if i.MatchManaged == nil {
				continue
			}
			managed, matchErr := i.MatchManaged(ctx, "antigravity", native.String, "orca", name.String)
			if matchErr != nil || !managed {
				continue
			}
		}
		root, err := acpAccountRoot(path, account.String)
		if err == nil {
			item.Native, item.Root = native.String, root
			result.Rows = append(result.Rows, item)
		}
	}
	return result, rows.Err()
}

func openOrcaDatabase(path string) (*sql.DB, error) {
	if path == "" {
		return nil, os.ErrNotExist
	}
	if _, err := os.Lstat(path); err != nil {
		return nil, err
	}
	if !safeDatabase(path) {
		return nil, errors.New("Orca 数据库文件路径无效")
	}
	query := url.Values{"mode": {"ro"}, "_pragma": {"query_only(1)", "busy_timeout(200)"}}
	return sql.Open("sqlite", databaseURI(path, query))
}

func safeDatabase(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		file := path + suffix
		info, err := os.Lstat(file)
		if os.IsNotExist(err) && suffix != "" {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || !unredirectedPath(file, info) {
			return false
		}
	}
	return true
}
