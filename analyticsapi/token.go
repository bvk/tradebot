package analyticsapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// CreateTokenFile creates a new 256-bit bearer token without printing it. It
// refuses to overwrite an existing file; rotation is an explicit operator step.
func CreateTokenFile(name string) error {
	if name == "" {
		return errors.New("analytics token file is required")
	}
	if runtime.GOOS == "windows" {
		return errors.New("automatic token creation is unsupported on Windows; create the token file and restrict its ACL before use")
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return fmt.Errorf("create analytics token directory: %w", err)
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return fmt.Errorf("generate analytics token: %w", err)
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create analytics token file: %w", err)
	}
	defer f.Close()
	if _, err := f.WriteString(base64.RawURLEncoding.EncodeToString(b) + "\n"); err != nil {
		return fmt.Errorf("write analytics token file: %w", err)
	}
	return nil
}
