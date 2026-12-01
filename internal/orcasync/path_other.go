//go:build !windows

package orcasync

import (
	"github.com/yyxxd/agent-title-manager/internal/platform"
	"os"
)

func samePath(left, right string) bool { return platform.SamePath(left, right) }
func unredirectedPath(path string, info os.FileInfo) bool {
	return platform.UnredirectedPath(path, info)
}
