package orcasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"time"
)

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
	// 查询的超时只限制 SQLite 翻页。核对每个文件、原生账户和回合时不再持有游标。
	pageCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	observedAt := time.Now().UnixMilli()
	rows, err := db.QueryContext(pageCtx, `
		SELECT session_id, json_extract(record_json, '$.providerHandleChain[#-1].handle.nativeId'),
		       json_extract(record_json, '$.lastTurn.at'),
		       record_json,
		       coalesce(json_extract(record_json, '$.conversationName'), ''), coalesce(json_extract(record_json, '$.conversationNameSource'), '')
		FROM agent_session_records
		WHERE CASE WHEN json_valid(record_json) THEN (
		  json_extract(record_json, '$.schemaVersion') = 2
		  AND json_extract(record_json, '$.sessionId') = session_id
		  AND json_extract(record_json, '$.provider') = 'antigravity'
		  AND json_extract(record_json, '$.location.executionHostId') = 'local'
		  AND coalesce(json_extract(record_json, '$.launchedAccount.accountHome.variable'),json_extract(record_json, '$.accountHome.variable')) = 'GEMINI_HOME'
		  AND json_extract(record_json, '$.providerHandleChain[#-1].handle.transport') = 'acp'
		  AND json_extract(record_json, '$.providerHandleChain[#-1].handle.agent') = 'antigravity'
		  AND json_extract(record_json, '$.lastTurn.state') = 'settled'
		  AND json_extract(record_json, '$.lastTurn.outcome') = 'success'
		  AND json_type(record_json, '$.lastTurn.at') = 'integer'
		  AND json_extract(record_json, '$.lastTurn.at') > ?
		) ELSE 0 END
		  AND session_id COLLATE BINARY > ? AND (? = '' OR session_id = ?)
		  AND length(session_id) BETWEEN 8 AND 128 AND session_id NOT GLOB '*[^A-Za-z0-9_-]*'
		  AND substr(session_id,1,1) GLOB '[A-Za-z0-9]'
		ORDER BY session_id COLLATE BINARY LIMIT ?`, q.Since, q.After, q.Only, q.Only, q.Limit)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	type candidate struct {
		item                 settlement
		native, name, source sql.NullString
		raw                  string
	}
	var page []candidate
	for rows.Next() {
		var row candidate
		if err := rows.Scan(&row.item.Orca, &row.native, &row.item.At, &row.raw, &row.name, &row.source); err != nil {
			return result, err
		}
		page = append(page, row)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return result, err
	}
	cancel()
	if len(page) == q.Limit {
		result.Next = page[len(page)-1].item.Orca
	}
	for _, row := range page {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		item, native, name, source, raw := row.item, row.native, row.name, row.source, row.raw
		if !validACPDomainID(item.Orca) || !nativeID.MatchString(native.String) {
			continue
		}
		var record orcaRegistryRecord
		if json.Unmarshal([]byte(raw), &record) != nil {
			continue
		}
		locator, err := locateACPRecord(path, native.String, true, record)
		if err == nil && locator.TitleRoot != "" {
			item.Native, item.Root, item.TitleRoot, item.Scope, item.TranscriptFile = native.String, locator.TranscriptRoot, locator.TitleRoot, locator.Scope, locator.TranscriptFile
			if source.String == "user" {
				if i.MatchManaged == nil {
					continue
				}
				managed, matchErr := i.MatchManaged(ctx, "antigravity", native.String, item.Orca, locator.Scope, name.String)
				if matchErr != nil || !managed {
					if matchErr == nil && i.ProtectChat != nil && validTitle(name.String) {
						source := RegistrySource("antigravity", "orca")
						if err := i.protectObservedChat(ctx, source.Agent, native.String, item.Orca, locator.Scope, source.Scope, name.String, observedAt); err != nil {
							return result, err
						}
					}
					continue
				}
			}
			probe, done := context.WithTimeout(ctx, time.Second)
			verified := item.verifyRound(probe, db, record)
			done()
			if verified {
				result.Rows = append(result.Rows, item)
			}
		}
	}
	return result, nil
}
