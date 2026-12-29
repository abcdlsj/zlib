package cli

// The account command tests live in this file (sorted after root_test.go) so
// they run after TestHiddenCompletionCommandGeneratesZshScript. That test must
// be the first rootCmd execution in the package: cobra binds the completion
// subcommands' output writer on first execute, and a later call captures the
// previous test's buffer.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/heartleo/zlib/internal/config"
)

func TestAccountCommandsManagePool(t *testing.T) {
	isolateConfigHome(t)
	t.Setenv(accountEnvVar, "")
	rootCmd.PersistentFlags().Set("account", "")
	t.Cleanup(func() {
		rootCmd.PersistentFlags().Set("account", "")
		rootCmd.PersistentFlags().Lookup("account").Changed = false
	})
	savePoolAccount(t, "default", "1")
	savePoolAccount(t, "backup", "2")

	out, err := executeRootForTest(t, "account", "use", "backup")
	if err != nil {
		t.Fatalf("account use backup: %v", err)
	}
	if !strings.Contains(out, "Active account: backup") {
		t.Errorf("output = %q", out)
	}
	cfg, err := config.LoadConfig()
	if err != nil || cfg.ActiveAccount != "backup" {
		t.Fatalf("ActiveAccount = %q, %v; want backup", cfg.ActiveAccount, err)
	}
	if got := selectedAccountName(); got != "backup" {
		t.Errorf("selectedAccountName() = %q, want backup", got)
	}
	t.Setenv(accountEnvVar, "default")
	if got := selectedAccountName(); got != "default" {
		t.Errorf("selectedAccountName() with env = %q, want default", got)
	}
	rootCmd.PersistentFlags().Set("account", "extra")
	if got := selectedAccountName(); got != "extra" {
		t.Errorf("selectedAccountName() with flag = %q, want extra", got)
	}
	rootCmd.PersistentFlags().Set("account", "")
	rootCmd.PersistentFlags().Lookup("account").Changed = false
	t.Setenv(accountEnvVar, "")

	out, err = executeRootForTest(t, "account", "list", "--json", "--no-check")
	if err != nil {
		t.Fatalf("account list --json: %v", err)
	}
	var listed accountListResult
	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		t.Fatalf("account list output is not JSON: %v\n%s", err, out)
	}
	if len(listed.Accounts) != 2 || listed.Accounts[0].Name != "default" || listed.Accounts[1].Name != "backup" || !listed.Accounts[1].Active {
		t.Errorf("listed accounts = %+v", listed.Accounts)
	}

	if _, err := executeRootForTest(t, "account", "remove", "default"); err == nil {
		t.Error("removing the default account succeeded")
	}
	if _, err := executeRootForTest(t, "account", "remove", "backup"); err != nil {
		t.Fatalf("account remove backup: %v", err)
	}
	cfg, err = config.LoadConfig()
	if err != nil || cfg.ActiveAccount != "" {
		t.Errorf("ActiveAccount after removing active account = %q, %v; want empty", cfg.ActiveAccount, err)
	}
	if _, err := executeRootForTest(t, "account", "use", "backup"); err == nil {
		t.Error("using a removed account succeeded")
	}
}

func TestAccountAddRejectsInvalidNames(t *testing.T) {
	isolateConfigHome(t)
	for _, name := range []string{"default", "bad/name", ".hidden"} {
		if _, err := executeRootForTest(t, "account", "add", name); err == nil {
			t.Errorf("account add %q succeeded", name)
		}
	}
}
