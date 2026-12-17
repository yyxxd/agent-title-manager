package orcasync

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// 与观察器共用只创建一次的起点。观察器稍后启动或应用重开时不得前移时间界线。
func (i *Integration) StartSettlement(agent string) error {
	provider := agent
	switch agent {
	case "antigravity":
		provider = "acp"
	case "codex":
	default:
		return nil
	}
	_, err := settlementStart(i.ObserverProfile, provider, orcaDatabase(), time.Now())
	return err
}

func settlementStart(profile, provider, source string, now time.Time) (int64, error) {
	if profile == "" {
		return now.UnixMilli(), nil
	}
	info, err := os.Lstat(profile)
	if err != nil || !info.IsDir() || !unredirectedPath(profile, info) {
		return 0, errors.New("invalid settlement checkpoint directory")
	}
	scope := nativeScopeDigest(source)
	if scope == "" {
		return 0, errors.New("missing settlement source")
	}
	path := filepath.Join(profile, fmt.Sprintf("settlement-v1-%s-%s.start", provider, scope))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		_, writeErr := fmt.Fprint(f, now.UnixMilli())
		return now.UnixMilli(), errors.Join(writeErr, f.Sync(), f.Close())
	}
	if !errors.Is(err, os.ErrExist) {
		return 0, err
	}
	data, err := readSettlementState(path, 32)
	if err != nil {
		return 0, err
	}
	stamp, err := strconv.ParseInt(data, 10, 64)
	if err != nil || stamp <= 0 {
		return 0, errors.New("invalid settlement checkpoint timestamp")
	}
	return stamp, nil
}

type settlementCursor struct {
	start int64
	after string
	path  string
}

func openSettlementCursor(profile, provider, source string, now time.Time) (settlementCursor, error) {
	start, err := settlementStart(profile, provider, source, now)
	c := settlementCursor{start: start}
	if err != nil || profile == "" {
		return c, err
	}
	c.path = filepath.Join(profile, fmt.Sprintf("settlement-v1-%s-%s.page", provider, nativeScopeDigest(source)))
	c.after, err = readSettlementState(c.path, 128)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if c.after != "" && !sessionID.MatchString(c.after) {
		return c, errors.New("invalid settlement page checkpoint")
	}
	return c, err
}

func (c *settlementCursor) advance(next string) error {
	if c.path == "" || c.after == next {
		return nil
	}
	if next != "" && !sessionID.MatchString(next) {
		return errors.New("invalid settlement page position")
	}
	dir := filepath.Dir(c.path)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !unredirectedPath(dir, info) {
		return errors.New("invalid settlement checkpoint directory")
	}
	f, err := os.CreateTemp(dir, filepath.Base(c.path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(next)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), c.path); err != nil {
		return err
	}
	c.after = next
	return nil
}

func readSettlementState(path string, limit int64) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || !unredirectedPath(path, info) || info.Size() > limit {
		return "", errors.New("invalid settlement checkpoint")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return "", errors.New("settlement checkpoint changed during read")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return "", errors.New("invalid settlement checkpoint length")
	}
	return string(data), err
}
