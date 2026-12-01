//go:build !production

package frontend

import "io/fs"

// Assets returns an empty filesystem for developer and test builds. Production
// builds use assets.go with the production tag and embed frontend/dist.
func Assets() fs.FS { return emptyFS{} }

type emptyFS struct{}

func (emptyFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }
