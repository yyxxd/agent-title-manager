package canary

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/ipc"
	"github.com/yyxxd/agent-title-manager/internal/platform"
	"golang.org/x/sys/windows"
)

type Config struct {
	Root, DataDir, Mode, Lease string
	Expires                    time.Time
	PreviousSchema             int
	Target                     engine.CanaryTarget
	NativeTitleFile            string
	OrcaTitleFile              string

	path    string
	initial []byte
}

var leasePattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var errConfig = errors.New("invalid or expired canary configuration")

func fileBytes(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16<<10 || !platform.UnredirectedPath(path, info) {
		return nil, errConfig
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || !platform.HasSingleFileLink(f) {
		return nil, errConfig
	}
	return io.ReadAll(io.LimitReader(f, 16<<10+1))
}

func Load(path string) (Config, error) {
	var c Config
	if !filepath.IsAbs(path) {
		return c, errConfig
	}
	wire, err := fileBytes(path)
	if err != nil {
		return c, err
	}
	d := json.NewDecoder(bytes.NewReader(wire))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
		return c, errConfig
	}
	c.path, c.initial = path, wire
	if !leasePattern.MatchString(c.Lease) || !c.Allows(path) || !c.Allows(c.DataDir) ||
		!c.Live() || c.Expires.After(time.Now().Add(15*time.Minute)) || !privateRoot(c.Root) || !privateRoot(path) {
		return c, errConfig
	}
	switch c.Mode {
	case "migrate", "observe":
		if c.Target != (engine.CanaryTarget{}) || c.NativeTitleFile != "" || c.OrcaTitleFile != "" {
			return c, errConfig
		}
	case "allow-test":
		if !engine.ValidCanaryTarget(c.Target) || c.Target.CreatedAfter > time.Now().UnixMilli() {
			return c, errConfig
		}
		if c.Target.OrcaID == "" {
			if c.NativeTitleFile != "" || c.OrcaTitleFile != "" {
				return c, errConfig
			}
		} else if !c.Allows(c.NativeTitleFile) || !c.Allows(c.OrcaTitleFile) ||
			!filepath.IsLocal(filepath.Base(c.NativeTitleFile)) || !filepath.IsLocal(filepath.Base(c.OrcaTitleFile)) ||
			!platform.SamePath(filepath.Dir(c.NativeTitleFile), filepath.Join(c.Root, "title-fixtures")) ||
			!platform.SamePath(filepath.Dir(c.OrcaTitleFile), filepath.Join(c.Root, "title-fixtures")) ||
			platform.SamePath(c.NativeTitleFile, c.OrcaTitleFile) {
			return c, errConfig
		}
	default:
		return c, errConfig
	}
	return c, nil
}

func (c Config) Live() bool {
	if !time.Now().Before(c.Expires) {
		return false
	}
	wire, err := fileBytes(c.path)
	return err == nil && bytes.Equal(wire, c.initial)
}

func (c Config) Proof() engine.CanaryWriteProof {
	digest := sha256.Sum256(c.initial)
	deadline := time.Now().Add(2 * time.Second)
	if c.Expires.Before(deadline) {
		deadline = c.Expires
	}
	return engine.CanaryWriteProof{SHA256: hex.EncodeToString(digest[:]), ExpiresAt: deadline.UnixMilli()}
}

func (c Config) Allows(path string) bool {
	if !localPath(c.Root) || !localPath(path) {
		return false
	}
	rel, err := filepath.Rel(c.Root, path)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || !platform.UnredirectedPath(path, info) {
		return false
	}
	if info.IsDir() {
		return true
	}
	if !info.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	actual, err := file.Stat()
	return err == nil && os.SameFile(info, actual) && platform.HasSingleFileLink(file)
}

func localPath(path string) bool {
	return filepath.IsAbs(path) && len(filepath.VolumeName(path)) == 2 &&
		!strings.Contains(strings.TrimPrefix(path, filepath.VolumeName(path)), ":") &&
		filepath.Clean(path) == path
}

func privateRoot(path string) bool {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	user, userErr := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || userErr != nil || !owner.Equals(user.User.Sid) {
		return false
	}
	sddl := sd.String()
	_, acl, found := strings.Cut(sddl, "D:P")
	if !found {
		return false
	}
	acl = strings.TrimPrefix(strings.TrimPrefix(acl, "AR"), "AI")
	for strings.HasPrefix(acl, "(") {
		ace, rest, ok := strings.Cut(acl[1:], ")")
		f := strings.Split(ace, ";")
		if !ok || len(f) != 6 || f[0] != "A" || f[5] != "SY" && f[5] != owner.String() {
			return false
		}
		acl = rest
	}
	return acl == ""
}

// Consume burns the authorization before any database write or pipe creation.
func (c Config) Consume() error {
	if !c.Live() {
		return errConfig
	}
	p := filepath.Join(c.Root, "used-"+c.Lease)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errConfig
	}
	_, err = f.WriteString(c.Mode)
	return errors.Join(err, f.Sync(), f.Close())
}

func (c Config) Scope(nonce string) (string, error) {
	dir, scope, err := ipc.Profile()
	if err != nil || scope == "" || !platform.SamePath(dir, c.DataDir) || !leasePattern.MatchString(nonce) {
		return "", errConfig
	}
	return scope + "." + nonce, nil
}

func NewNonce() string {
	var nonce [16]byte
	rand.Read(nonce[:])
	return hex.EncodeToString(nonce[:])
}
