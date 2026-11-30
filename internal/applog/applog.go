// Package applog provides the process-wide, redacted rotating log sink.
package applog

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	DefaultMaxBytes = 1 << 20
	DefaultBackups  = 3
)

var (
	secretPattern       = regexp.MustCompile(`(?i)(bearer\s+|(?:api[_-]?key|token|password|secret|credential)\s*[:=]\s*)[^\s,"']+`)
	quotedSecretPattern = regexp.MustCompile(`(?i)((?:api[_-]?key|token|password|secret|credential)\s*[:=]\s*)["'][^"']*["']`)
)

// Redact removes common credential values. Callers must never pass title or
// conversation content to the logging API.
func Redact(s string) string {
	s = quotedSecretPattern.ReplaceAllString(s, `${1}[REDACTED]`)
	return secretPattern.ReplaceAllString(s, `${1}[REDACTED]`)
}

type RotatingWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	backups  int
	file     *os.File
	size     int64
}

func New(path string, maxBytes int64, backups int) (*RotatingWriter, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if backups < 1 {
		backups = DefaultBackups
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	w := &RotatingWriter{path: path, maxBytes: maxBytes, backups: backups}
	if err := w.openLocked(); err != nil {
		return nil, err
	}
	return w, nil
}

func Default() (*RotatingWriter, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return New(filepath.Join(base, "AgentTitleManager", "logs", "atm.log"), DefaultMaxBytes, DefaultBackups)
}

func (w *RotatingWriter) openLocked() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	w.file, w.size = f, info.Size()
	return nil
}

func (w *RotatingWriter) rotateLocked() error {
	if w.file != nil {
		if err := w.file.Close(); err != nil {
			return err
		}
		w.file = nil
	}
	for i := w.backups - 1; i >= 1; i-- {
		old, next := fmt.Sprintf("%s.%d", w.path, i), fmt.Sprintf("%s.%d", w.path, i+1)
		if err := os.Remove(next); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(old, next); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.Rename(w.path, w.path+".1"); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(w.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	w.size = 0
	return w.openLocked()
}

func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, raw := range strings.Split(strings.ReplaceAll(string(p), "\r\n", "\n"), "\n") {
		if raw == "" && len(p) > 0 && p[len(p)-1] == '\n' {
			continue
		}
		b := []byte(Redact(raw) + "\n")
		if w.size > 0 && w.size+int64(len(b)) > w.maxBytes {
			if err := w.rotateLocked(); err != nil {
				return 0, err
			}
		}
		n, err := w.file.Write(b)
		w.size += int64(n)
		if err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}
func (w *RotatingWriter) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return os.ErrClosed
	}
	return w.file.Sync()
}
func (w *RotatingWriter) Logf(format string, args ...any) {
	_, _ = io.WriteString(w, time.Now().Format(time.RFC3339)+" "+fmt.Sprintf(format, args...))
}
