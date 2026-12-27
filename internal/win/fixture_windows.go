//go:build windows

package win

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"clipboard.local/router/internal/core"
)

const (
	FixtureRootEnv  = "NW_CLIPBOARD_ROUTER_FIXTURE_ROOT"
	FixtureTokenEnv = "NW_CLIPBOARD_ROUTER_FIXTURE_TOKEN"
	fixtureMarker   = ".clipboard-router-test-instance.json"
)

type fixtureIdentity struct {
	Schema    int    `json:"schemaVersion"`
	Purpose   string `json:"purpose"`
	TokenHash string `json:"tokenHash"`
}

// fixturePath refuses a test root overlapping the normal user's application
// store, including either ancestor direction. Test roots must already be owned
// local paths; no implicit fallback to the live profile is permitted.
func fixturePath(root string) (string, error) {
	if !filepath.IsAbs(root) || strings.HasPrefix(root, `\\`) {
		return "", errors.New("Test-instance root must be an absolute local path.")
	}
	root = filepath.Clean(root)
	normal, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	live := filepath.Join(normal, "Nobodyworld", "ClipboardRouter")
	a, b := strings.ToLower(root), strings.ToLower(filepath.Clean(live))
	if a == b || strings.HasPrefix(a, b+string(os.PathSeparator)) || strings.HasPrefix(b, a+string(os.PathSeparator)) {
		return "", errors.New("Test instance must be disjoint from the ordinary Clipboard Router data directory.")
	}
	if err = NoReparse(root); err != nil {
		return "", err
	}
	return root, nil
}

// NewFixtureRoot creates the one approved test root exclusively. The secret is
// scoped to child process environments; its hash, not plaintext, is persisted.
// This identity prevents accidental use of a production root, not same-user
// malicious software, which is outside this application's isolation boundary.
func NewFixtureRoot(root string) (string, error) {
	root, err := fixturePath(root)
	if err != nil {
		return "", err
	}
	if err = os.Mkdir(root, 0700); err != nil {
		return "", fmt.Errorf("Test root must be new: %w", err)
	}
	if err = PrivateDir(root); err != nil {
		return "", err
	}
	token := core.ID()
	record := fixtureIdentity{Schema: 1, Purpose: "isolated-cli-live-setup", TokenHash: core.Hash(token)}
	data, err := json.Marshal(record)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(filepath.Join(root, fixtureMarker), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return "", writeErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return token, nil
}

// FixtureOverride returns active=true only when both environment values and
// the exact protected on-disk marker agree. A partial/invalid environment is an
// error, never permission to silently fall back to the user's normal store.
func FixtureOverride() (root string, active bool, err error) {
	root, token := os.Getenv(FixtureRootEnv), os.Getenv(FixtureTokenEnv)
	if root == "" && token == "" {
		return "", false, nil
	}
	if root == "" || len(token) != 32 || strings.Trim(token, "0123456789abcdef") != "" {
		return "", false, errors.New("Incomplete or invalid isolated test-instance identity.")
	}
	root, err = fixturePath(root)
	if err != nil {
		return "", false, err
	}
	marker := filepath.Join(root, fixtureMarker)
	if err = NoReparse(marker); err != nil {
		return "", false, err
	}
	info, err := os.Lstat(marker)
	if err != nil {
		return "", false, fmt.Errorf("Test-instance marker unavailable: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > 512 {
		return "", false, errors.New("Invalid isolated test-instance marker type/size.")
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		return "", false, err
	}
	var record fixtureIdentity
	if err = json.Unmarshal(raw, &record); err != nil {
		return "", false, err
	}
	if record.Schema != 1 || record.Purpose != "isolated-cli-live-setup" || record.TokenHash != core.Hash(token) {
		return "", false, errors.New("Isolated test-instance identity does not match the protected marker.")
	}
	return root, true, nil
}

// FixtureEnvironment strips inherited fixture selectors (case-insensitively on
// Windows) before binding exactly one new child instance. No parent env changes.
func FixtureEnvironment(root, token string) []string {
	vars := make([]string, 0, len(os.Environ())+2)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, FixtureRootEnv) || strings.EqualFold(key, FixtureTokenEnv) {
			continue
		}
		vars = append(vars, entry)
	}
	return append(vars, FixtureRootEnv+"="+root, FixtureTokenEnv+"="+token)
}
