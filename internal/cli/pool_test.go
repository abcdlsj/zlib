package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
	"github.com/spf13/cobra"
)

func TestIsQuotaExhaustedError(t *testing.T) {
	exhausted := []string{
		"zlibrary: EAPI book failed: Daily limit reached",
		"zlibrary: EAPI file request failed: download limit exceeded",
		"quota exceeded",
		"Too many downloads today",
	}
	for _, msg := range exhausted {
		if !isQuotaExhaustedError(fmt.Errorf("%s", msg)) {
			t.Errorf("isQuotaExhaustedError(%q) = false, want true", msg)
		}
	}
	other := []string{
		"zlibrary: unexpected HTTP status 500",
		"zlibrary: EAPI book failed: not found",
		"network request timed out",
	}
	for _, msg := range other {
		if isQuotaExhaustedError(fmt.Errorf("%s", msg)) {
			t.Errorf("isQuotaExhaustedError(%q) = true, want false", msg)
		}
	}
	if isQuotaExhaustedError(nil) {
		t.Error("isQuotaExhaustedError(nil) = true")
	}
}

func TestPickPoolMemberSkipsUnusableAndExhausted(t *testing.T) {
	usable := zlib.NewClient()
	members := []*poolMember{
		{name: "broken", err: "session expired"},
		{name: "empty", client: usable, remaining: 0},
		{name: "stale", client: usable, remaining: 2},
		{name: "other", client: usable, remaining: 5},
	}
	got := pickPoolMember(members)
	if got == nil || got.name != "stale" {
		t.Fatalf("pickPoolMember = %+v, want stale", got)
	}
	if members[0].client != nil {
		t.Error("a skipped member should have no client")
	}
	for _, member := range members {
		member.remaining = 0
	}
	if got := pickPoolMember(members); got != nil {
		t.Errorf("pickPoolMember with no quota = %+v, want nil", got)
	}
}

// poolFixture serves EAPI profile, book, file-link and file responses for
// several accounts, tracking each account's real remaining quota by the
// remix-userid header the client sends.
type poolFixture struct {
	t  *testing.T
	mu sync.Mutex
	// quota is the real remaining downloads per account id.
	quota map[string]int
	// reported is what the profile endpoint claims, when it differs from the
	// real quota (to simulate a stale quota read).
	reported map[string]int
	srv      *httptest.Server
}

func newPoolFixture(t *testing.T, quota, reported map[string]int) *poolFixture {
	t.Helper()
	f := &poolFixture{t: t, quota: quota, reported: reported}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *poolFixture) serve(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("remix-userid")
	if userID == "" {
		if cookie, err := r.Cookie("remix_userid"); err == nil {
			userID = cookie.Value
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/eapi/user/profile":
		remaining, ok := f.quota[userID]
		if !ok {
			http.Error(w, "unknown user", http.StatusUnauthorized)
			return
		}
		if override, set := f.reported[userID]; set {
			remaining = override
		}
		fmt.Fprintf(w, `{"success":1,"user":{"id":%s,"name":"reader%s","email":"reader%s@example.com","downloads_today":%d,"downloads_limit":10}}`,
			userID, userID, userID, 10-remaining)
	case strings.HasPrefix(r.URL.Path, "/eapi/book/") && strings.HasSuffix(r.URL.Path, "/file"):
		fmt.Fprintf(w, `{"success":1,"file":{"downloadLink":%q}}`, f.srv.URL+"/files"+r.URL.Path)
	case strings.HasPrefix(r.URL.Path, "/eapi/book/") && r.URL.Path != "/eapi/book/search":
		if f.quota[userID] <= 0 {
			fmt.Fprint(w, `{"success":0,"error":"Daily limit reached"}`)
			return
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/eapi/book/"), "/")
		if len(parts) != 2 {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"success":1,"book":{"id":%s,"hash":%q,"title":"Book %s","extension":"epub"}}`, parts[0], parts[1], parts[0])
	case strings.HasPrefix(r.URL.Path, "/files/"):
		if f.quota[userID] <= 0 {
			fmt.Fprint(w, `{"success":0,"error":"Daily limit reached"}`)
			return
		}
		f.quota[userID]--
		parts := strings.Split(strings.TrimSuffix(r.URL.Path, "/file"), "/")
		bookID := parts[len(parts)-2]
		body := []byte("content-" + bookID)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.epub"`, bookID))
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		w.Write(body)
	default:
		http.NotFound(w, r)
	}
}

func savePoolAccount(t *testing.T, name, userID string) {
	t.Helper()
	err := config.SaveAccountSession(name, config.Session{
		Cookies: map[string]string{"remix_userid": userID, "remix_userkey": "FAKE-KEY"},
		Domain:  "https://z-lib.gd",
		Mode:    "eapi",
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRunPoolDownloadSpreadsAcrossAccountsAndRetriesExhausted(t *testing.T) {
	isolateConfigHome(t)
	t.Setenv(accountEnvVar, "")
	// default has one real download; backup's profile claims one but the
	// server has none (stale read), so it must fall through to extra.
	fixture := newPoolFixture(t,
		map[string]int{"1": 1, "2": 0, "3": 1},
		map[string]int{"2": 1},
	)
	savePoolAccount(t, "default", "1")
	savePoolAccount(t, "backup", "2")
	savePoolAccount(t, "extra", "3")

	previous := poolClientForSession
	poolClientForSession = func(session config.Session) (*zlib.Client, error) {
		c := zlib.NewClient(zlib.WithDomain(fixture.srv.URL))
		c.SetCookies(session.Cookies)
		return c, nil
	}
	t.Cleanup(func() { poolClientForSession = previous })

	dir := t.TempDir()
	var out, errOut bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)

	err := runPoolDownload(cmd, []string{"42:abc", "43:abc", "44:abc"}, dir, true, true)
	if err == nil || !strings.Contains(err.Error(), "1 of 3 downloads failed") {
		t.Fatalf("runPoolDownload error = %v, want 1 of 3 failed", err)
	}
	var result poolResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out.String())
	}
	if result.Downloaded != 2 || result.Failed != 1 {
		t.Fatalf("downloaded=%d failed=%d, want 2/1", result.Downloaded, result.Failed)
	}
	if !result.Results[0].OK || result.Results[0].Account != "default" {
		t.Errorf("first result = %+v, want ok via default", result.Results[0])
	}
	if !result.Results[1].OK || result.Results[1].Account != "extra" {
		t.Errorf("second result = %+v, want ok via extra after backup was exhausted", result.Results[1])
	}
	if result.Results[2].OK || !strings.Contains(result.Results[2].Error, "quota") {
		t.Errorf("third result = %+v, want quota failure", result.Results[2])
	}
	wantAccounts := []poolAccountResult{
		{Name: "default", Used: 1, Remaining: 0},
		{Name: "backup", Used: 0, Remaining: 0},
		{Name: "extra", Used: 1, Remaining: 0},
	}
	if len(result.Accounts) != len(wantAccounts) {
		t.Fatalf("accounts = %+v, want %+v", result.Accounts, wantAccounts)
	}
	for i, want := range wantAccounts {
		got := result.Accounts[i]
		if got.Name != want.Name || got.Used != want.Used || got.Remaining != want.Remaining || got.Error != "" {
			t.Errorf("account[%d] = %+v, want %+v", i, got, want)
		}
	}
	if len(fixture.quota) != 3 || fixture.quota["1"] != 0 || fixture.quota["3"] != 0 {
		t.Errorf("server quota = %v, want default and extra spent", fixture.quota)
	}
	for _, id := range []string{"42", "43"} {
		p := filepath.Join(dir, id+".epub")
		data, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("missing saved file %s: %v", p, err)
		} else if string(data) != "content-"+id {
			t.Errorf("%s = %q, want content-%s", p, data, id)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "44.epub")); !os.IsNotExist(err) {
		t.Errorf("44.epub should not exist: %v", err)
	}
}

func TestRunPoolDownloadWithoutSavedAccounts(t *testing.T) {
	isolateConfigHome(t)
	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := runPoolDownload(cmd, []string{"42:abc"}, t.TempDir(), true, true); err == nil {
		t.Fatal("runPoolDownload with no accounts succeeded")
	}
}
