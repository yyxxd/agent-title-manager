package pluginmgr

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
)

type registryTurn struct{ revision, state, reason string }

type registryLine struct {
	Type, SessionID, Status, Source string
	IsAPIErrorMessage               bool `json:"isApiErrorMessage"`
	InterruptedByCancel             bool `json:"interruptedByCancel"`
	Message                         struct {
		Role, StopReason string
		ClaudeStop       string `json:"stop_reason"`
	}
	Payload struct{ Type string }
}

func readRegistryContent(agent, id string, f *os.File, size int64) (bool, registryTurn, error) {
	if size == 0 {
		return false, registryTurn{}, nil
	}
	first, err := bufio.NewReader(io.LimitReader(f, 256<<10)).ReadBytes('\n')
	if errors.Is(err, io.EOF) && !json.Valid(first) {
		return false, registryTurn{}, nil
	}
	var head struct {
		Type, ID, SessionID string
		Payload             struct{ ID string }
	}
	if json.Unmarshal(first, &head) != nil {
		return false, registryTurn{}, errors.New("invalid first record")
	}
	switch agent {
	case "codex":
		if head.Type != "session_meta" || head.Payload.ID != id {
			return false, registryTurn{}, errors.New("invalid Codex identity")
		}
	case "pi":
		if head.Type != "session" || head.ID != id {
			return false, registryTurn{}, errors.New("invalid Pi identity")
		}
	case "claude":
		if head.SessionID != id {
			// Claude can emit bookkeeping without a session ID at the head.
			if head.SessionID != "" {
				return false, registryTurn{}, errors.New("invalid Claude identity")
			}
		}
	}
	start := max(0, size-(256<<10))
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return false, registryTurn{}, err
	}
	tail, err := io.ReadAll(io.LimitReader(f, 256<<10))
	if err != nil {
		return false, registryTurn{}, err
	}
	lines := strings.Split(string(tail), "\n")
	if start > 0 {
		lines = lines[1:]
	}
	if len(lines) > 1 && !json.Valid([]byte(lines[len(lines)-1])) {
		lines = lines[:len(lines)-1]
	}
	identity, turn := agent != "claude" || head.SessionID == id, registryTurn{}
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row registryLine
		if json.Unmarshal([]byte(line), &row) != nil {
			return false, registryTurn{}, errors.New("malformed session record")
		}
		identity = identity || row.SessionID == id
		if row.SessionID != "" && row.SessionID != id {
			continue
		}
		if state, reason, changed := registryTurnState(agent, row); changed && identity {
			sum := sha256.Sum256([]byte(line))
			turn = registryTurn{hex.EncodeToString(sum[:]), state, reason}
		}
	}
	return identity, turn, nil
}

func registryTurnState(agent string, row registryLine) (string, string, bool) {
	switch agent {
	case "codex":
		if row.Type == "event_msg" {
			switch row.Payload.Type {
			case "task_complete", "turn_complete":
				return "ready", "", true
			case "task_started", "turn_started":
				return "awaiting_content", "content_pending", true
			case "turn_aborted":
				return "cancelled", "cancelled", true
			case "error":
				return "failed", "provider_failed", true
			}
		}
	case "claude":
		if row.Type == "user" && row.InterruptedByCancel {
			return "cancelled", "cancelled", true
		}
		if row.Type == "assistant" && row.IsAPIErrorMessage {
			return "failed", "provider_failed", true
		}
		if row.Type == "assistant" && row.Message.ClaudeStop == "end_turn" {
			return "ready", "", true
		}
		if row.Type == "user" {
			return "awaiting_content", "content_pending", true
		}
	case "pi":
		if row.Type == "message" {
			switch row.Message.Role {
			case "user":
				return "awaiting_content", "content_pending", true
			case "assistant":
				switch row.Message.StopReason {
				case "stop":
					return "ready", "", true
				case "aborted":
					return "cancelled", "cancelled", true
				case "error":
					return "failed", "provider_failed", true
				}
			}
		}
	case "antigravity":
		if row.Type == "ERROR_MESSAGE" {
			return "failed", "provider_failed", true
		}
		if row.Type == "USER_INPUT" && row.Source == "USER_EXPLICIT" {
			return "awaiting_content", "content_pending", true
		}
		if row.Type == "PLANNER_RESPONSE" && row.Source == "MODEL" && (row.Status == "" || row.Status == "DONE") {
			return "ready", "", true
		}
	}
	return "", "", false
}
