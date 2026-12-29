package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ZLIB_DATA_DIR", "")
	return home
}

func TestValidAccountName(t *testing.T) {
	valid := []string{"a", "backup", "acct-2", "acct_2", "acct.2", "A1"}
	for _, name := range valid {
		if !ValidAccountName(name) {
			t.Errorf("ValidAccountName(%q) = false, want true", name)
		}
	}
	invalid := []string{"", "default", ".hidden", "..", "-dash", "_under", "with/slash", "with space", "备份", strings.Repeat("a", maxAccountNameLen+1)}
	for _, name := range invalid {
		if ValidAccountName(name) {
			t.Errorf("ValidAccountName(%q) = true, want false", name)
		}
	}
}

func TestAccountSessionRoundTrip(t *testing.T) {
	isolateHome(t)
	session := Session{
		Cookies: map[string]string{"remix_userid": "2", "remix_userkey": "FAKE-KEY"},
		Domain:  "https://z-lib.gd",
		Mode:    "eapi",
	}
	if err := SaveAccountSession("backup", session); err != nil {
		t.Fatalf("SaveAccountSession: %v", err)
	}
	got, err := LoadAccountSession("backup")
	if err != nil {
		t.Fatalf("LoadAccountSession: %v", err)
	}
	if !reflect.DeepEqual(got, session) {
		t.Errorf("loaded %+v, want %+v", got, session)
	}
	path, err := accountFile("backup")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("session file mode = %o, want 600", perm)
	}
	if want := filepath.Join("accounts", "backup.json"); !strings.HasSuffix(path, want) {
		t.Errorf("path %q does not end with %q", path, want)
	}
}

func TestListAccountNamesPutsDefaultFirst(t *testing.T) {
	isolateHome(t)
	if err := SaveAccountSession(DefaultAccountName, Session{Domain: "https://z-lib.gd"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"zeta", "alpha"} {
		if err := SaveAccountSession(name, Session{Domain: "https://z-lib.gd"}); err != nil {
			t.Fatal(err)
		}
	}
	// A stray file that is not a valid account name is ignored.
	dir, err := accountDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad name.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	names, err := ListAccountNames()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"default", "alpha", "zeta"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("ListAccountNames = %v, want %v", names, want)
	}
}

func TestListAccountNamesWithoutAnySession(t *testing.T) {
	isolateHome(t)
	names, err := ListAccountNames()
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 0 {
		t.Errorf("ListAccountNames = %v, want empty", names)
	}
}

func TestRemoveAccountSession(t *testing.T) {
	isolateHome(t)
	if err := SaveAccountSession("backup", Session{Domain: "https://z-lib.gd"}); err != nil {
		t.Fatal(err)
	}
	removed, err := RemoveAccountSession("backup")
	if err != nil || !removed {
		t.Fatalf("first remove = %v, %v; want true, nil", removed, err)
	}
	removed, err = RemoveAccountSession("backup")
	if err != nil || removed {
		t.Fatalf("second remove = %v, %v; want false, nil", removed, err)
	}
}

func TestInvalidAccountNameIsRejectedWhenSaving(t *testing.T) {
	isolateHome(t)
	for _, name := range []string{"", "../escape", "a/b", ".hidden"} {
		if err := SaveAccountSession(name, Session{Domain: "https://z-lib.gd"}); err == nil {
			t.Errorf("SaveAccountSession(%q) succeeded", name)
		}
		if _, err := LoadAccountSession(name); err == nil {
			t.Errorf("LoadAccountSession(%q) succeeded", name)
		}
	}
}

func TestAccountSessionIsNotSavedWithoutAHomeDirectory(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("ZLIB_DATA_DIR", "")
	t.Chdir(t.TempDir())
	if err := SaveAccountSession("backup", Session{Domain: "https://z-lib.gd"}); err == nil {
		t.Error("saved an account session without a home directory")
	}
	if _, err := os.Stat(".config"); !os.IsNotExist(err) {
		t.Errorf("a .config directory was created in the working directory: %v", err)
	}
}
