package applog

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRedact(t *testing.T) {
	got := Redact(`Authorization: Bearer abc123 api_key=secret-value password: "pw"`)
	if strings.Contains(got, "abc123") || strings.Contains(got, "secret-value") || strings.Contains(got, "pw") {
		t.Fatalf("secrets leaked: %s", got)
	}
}

func TestConcurrentWriteAndLineRotation(t *testing.T) {
	dir := t.TempDir()
	w, err := New(filepath.Join(dir, "atm.log"), 80, 2)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if _, err := w.Write([]byte("line-" + string(rune('a'+i)) + "\n")); err != nil {
					t.Error(err)
				}
			}
		}(i)
	}
	wg.Wait()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 2 {
		t.Fatalf("expected rotated files, got %d", len(entries))
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > 0 && data[len(data)-1] != '\n' {
			t.Fatalf("partial line in %s", e.Name())
		}
	}
}
