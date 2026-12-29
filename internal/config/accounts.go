package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DefaultAccountName is the account `zlib login` saves in session.json. Named
// pool accounts live next to it under accounts/<name>.json.
const DefaultAccountName = "default"

const maxAccountNameLen = 64

// ValidAccountName reports whether name can identify a pooled account. The
// default account is managed by login and logout, so it cannot be added as a
// named account.
func ValidAccountName(name string) bool {
	if name == "" || name == DefaultAccountName || len(name) > maxAccountNameLen {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case (r == '-' || r == '_' || r == '.') && i > 0:
		default:
			return false
		}
	}
	return true
}

// accountFile returns the path of name's session file. The default account is
// session.json; named accounts live in the accounts subdirectory, which keeps
// ListAccountNames and every lookup bounded to files this package wrote.
func accountFile(name string) (string, error) {
	if name == DefaultAccountName {
		return file("session.json")
	}
	if !ValidAccountName(name) {
		return "", fmt.Errorf("invalid account name %q: use letters, digits, '-', '_' or '.', not starting with punctuation", name)
	}
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "accounts", name+".json"), nil
}

// AccountSessionPath is where an account's session lives, for messages.
// Loading, saving and removing report a missing home directory instead of
// using this path.
func AccountSessionPath(name string) string {
	if name == DefaultAccountName {
		return SessionPath()
	}
	if p, err := accountFile(name); err == nil {
		return p
	}
	return shownPath(filepath.Join("accounts", name+".json"))
}

// LoadAccountSession reads the saved session of name.
func LoadAccountSession(name string) (Session, error) {
	if name == DefaultAccountName {
		return LoadSession()
	}
	path, err := accountFile(name)
	if err != nil {
		return Session{}, err
	}
	data, err := readFile(path)
	if err != nil {
		return Session{}, err
	}
	var s Session
	return s, json.Unmarshal(data, &s)
}

// SaveAccountSession writes name's session atomically with private permissions.
func SaveAccountSession(name string, s Session) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	path, err := accountFile(name)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

// RemoveAccountSession deletes name's session and reports whether a file
// existed.
func RemoveAccountSession(name string) (bool, error) {
	if name == DefaultAccountName {
		return RemoveSession()
	}
	path, err := accountFile(name)
	if err != nil {
		return false, err
	}
	err = removeFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// ListAccountNames returns every saved account name with the default account
// first when it is logged in, followed by the named accounts in sorted order.
func ListAccountNames() ([]string, error) {
	dir, err := accountDir()
	if err != nil {
		return nil, err
	}
	var names []string
	if sessionFile, err := file("session.json"); err == nil {
		if _, err := os.Stat(sessionFile); err == nil {
			names = append(names, DefaultAccountName)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var named []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		if !ValidAccountName(name) {
			continue
		}
		named = append(named, name)
	}
	sort.Strings(named)
	return append(names, named...), nil
}

// accountDir is where named account sessions live.
func accountDir() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "accounts"), nil
}
