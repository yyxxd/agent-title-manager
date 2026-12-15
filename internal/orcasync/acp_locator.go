package orcasync

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type acpLocator struct{ TranscriptRoot, TitleRoot, Scope, TranscriptFile string }

var errACPTranscriptFormat = errors.New("未核验 AGY 分块正文格式")

func findACPTranscript(result acpLocator, roots []string, native string, legacyOptional bool) (acpLocator, error) {
	for _, stem := range []string{"transcript_full", "transcript"} {
		for _, root := range roots {
			file, err := selectACPTranscriptStem(root, native, stem)
			if err == nil {
				result.TranscriptRoot, result.TranscriptFile = root, file
				return result, nil
			}
			if !errors.Is(err, os.ErrNotExist) {
				return result, err
			}
		}
	}
	if legacyOptional {
		return result, nil
	}
	return result, os.ErrNotExist
}

func selectACPTranscriptStem(root, native, stem string) (string, error) {
	logs := filepath.Join(root, "brain", native, ".system_generated", "logs")
	if err := validateACPDirectory(logs); err != nil {
		return "", err
	}
	file := filepath.Join(logs, stem+".jsonl")
	if info, err := os.Lstat(file); err == nil {
		if !info.Mode().IsRegular() || !unredirectedPath(file, info) {
			return "", ErrNativePending
		}
		if !completeACPTranscript(file, info) {
			return "", errACPTranscriptFormat
		}
		return file, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	chunks := filepath.Join(logs, "chunks", stem)
	if err := validateACPDirectory(chunks); err != nil {
		return "", err
	}
	return validateACPChunks(chunks)
}

func validateACPDirectory(path string) error {
	err := validateAccountDirectory(path)
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A missing leaf below a redirected ancestor cannot authorize fallback.
	for parent := filepath.Dir(path); parent != path; parent = filepath.Dir(path) {
		if parentErr := validateAccountDirectory(parent); !errors.Is(parentErr, os.ErrNotExist) {
			if parentErr != nil {
				return parentErr
			}
			return err
		}
		path = parent
	}
	return err
}

func completeACPTranscript(path string, want os.FileInfo) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	tail := make([]byte, min(want.Size(), 1<<20))
	if len(tail) == 0 {
		return false
	}
	start := want.Size() - int64(len(tail))
	if _, err := file.ReadAt(tail, start); err != nil || tail[len(tail)-1] != '\n' {
		return false
	}
	tail = bytes.TrimSpace(tail)
	if pos := bytes.LastIndexByte(tail, '\n'); pos >= 0 {
		tail = bytes.TrimSpace(tail[pos+1:])
	} else if start != 0 {
		return false
	}
	if !json.Valid(tail) || tail[0] != '{' {
		return false
	}
	info, err := file.Stat()
	return err == nil && os.SameFile(want, info) && info.Size() == want.Size() && info.ModTime() == want.ModTime()
}

func validateACPChunks(dir string) (string, error) {
	if err := validateAccountDirectory(dir); err != nil {
		return "", errACPTranscriptFormat
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var count int
	var total int64
	for _, entry := range files {
		if len(entry.Name()) <= 6 || !strings.HasSuffix(strings.ToLower(entry.Name()), ".jsonl") {
			continue
		}
		name := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || !unredirectedPath(name, info) {
			return "", errACPTranscriptFormat
		}
		count, total = count+1, total+info.Size()
		if count > 256 || total > 8<<20 || !validACPChunk(name, info) {
			return "", errACPTranscriptFormat
		}
	}
	if count == 0 {
		return "", errACPTranscriptFormat
	}
	return dir, nil
}

func validACPChunk(path string, want os.FileInfo) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !os.SameFile(want, info) || info.Size() != want.Size() {
		return false
	}
	if want.Size() > 0 {
		var ending [1]byte
		if _, err := file.ReadAt(ending[:], want.Size()-1); err != nil || ending[0] != '\n' {
			return false
		}
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		if line := strings.TrimSpace(scanner.Text()); line != "" && !json.Valid([]byte(line)) {
			return false
		}
	}
	info, err := file.Stat()
	return scanner.Err() == nil && err == nil && info.Size() == want.Size() && info.ModTime() == want.ModTime()
}

func validateAccountDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return errors.Join(ErrNativePending, err)
	}
	if !info.IsDir() || !unredirectedPath(path, info) {
		return fmt.Errorf("%w: 无法核验账户目录", ErrNativePending)
	}
	return nil
}

func localAccountPath(path string) bool {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") {
		return false
	}
	rest := strings.TrimPrefix(path, filepath.VolumeName(path))
	if strings.Contains(rest, ":") {
		return false
	}
	for _, part := range strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return false
		}
	}
	return true
}
