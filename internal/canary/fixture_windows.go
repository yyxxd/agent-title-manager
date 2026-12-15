package canary

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// WriteFixtureOrca uses two separate files in the private title-fixtures
// directory. A real Orca runtime must not be reached by this adapter.
func (c Config) WriteFixtureOrca(ctx context.Context, id, expected, title string) error {
	if !c.Live() || id != c.Target.OrcaID || !c.Allows(c.NativeTitleFile) || !c.Allows(c.OrcaTitleFile) {
		return engine.ErrCanaryWriteBlocked
	}
	native, err := fileBytes(c.NativeTitleFile)
	if err != nil || string(native) != title {
		return engine.ErrSyncReadPending
	}
	before, err := fileBytes(c.OrcaTitleFile)
	if err != nil {
		return engine.ErrSyncReadPending
	}
	target := c.OrcaTitleFile
	if err := engine.InspectSyncEndpoint(ctx, target, string(before), "auto"); err != nil {
		return err
	}
	if string(before) == title {
		return nil
	}
	if string(before) != expected || !c.Live() {
		return engine.ErrCanaryWriteBlocked
	}
	if err := engine.BeginSyncWrite(ctx, target); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".canary-title-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(title)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	current, err := fileBytes(target)
	if err != nil || string(current) != expected || !c.Live() {
		return engine.ErrSyncReadPending
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return err
	}
	if err := engine.RecordSyncReceipt(ctx, target); err != nil {
		return err
	}
	after, err := fileBytes(target)
	if err != nil || string(after) != title {
		return engine.ErrSyncReadPending
	}
	return engine.InspectSyncEndpoint(ctx, target, string(after), "auto")
}
