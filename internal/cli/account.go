package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/heartleo/zlib/internal/config"
	"github.com/spf13/cobra"
)

var accountCmd = &cobra.Command{
	Use:   "account",
	Short: "Manage a pool of Z-Library accounts",
	Long: `Manage named accounts for the download pool.

Each account keeps its own session, so their daily download quotas add up.
` + "`zlib login`" + ` manages the default account; ` + "`zlib account add`" + ` adds a named one.
Ordinary commands use the default account unless --account, $ZLIB_ACCOUNT or
` + "`zlib account use`" + ` selects another; ` + "`zlib download --pool`" + ` spreads IDs across
every saved account that still has quota left.`,
}

var accountAddCmd = &cobra.Command{
	Use:   "add <name>",
	Short: "Log in an account and store it in the pool",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		if !config.ValidAccountName(name) {
			return invalidAccountNameError(name)
		}
		if _, err := config.LoadAccountSession(name); err == nil {
			return fmt.Errorf("account %q already exists; remove it first with `zlib account remove %s`", name, name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := runLogin(cmd, func(s config.Session) error {
			return config.SaveAccountSession(name, s)
		}); err != nil {
			return err
		}
		// The login form can be cancelled before anything is saved.
		if _, err := config.LoadAccountSession(name); err != nil {
			return nil
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Saved as pool account %q (%s)\n", name, config.AccountSessionPath(name))
		return nil
	},
}

// accountInfo is one row of `zlib account list --json`.
type accountInfo struct {
	Name           string `json:"name"`
	Active         bool   `json:"active"`
	Email          string `json:"email,omitempty"`
	ID             string `json:"id,omitempty"`
	DailyAmount    int    `json:"daily_amount,omitempty"`
	DailyAllowed   int    `json:"daily_allowed,omitempty"`
	DailyRemaining int    `json:"daily_remaining"`
	QuotaKnown     bool   `json:"quota_known"`
	Error          string `json:"error,omitempty"`
}

// accountListResult is the `zlib account list --json` document.
type accountListResult struct {
	Accounts       []accountInfo `json:"accounts"`
	TotalRemaining int           `json:"total_remaining"`
}

var accountListCmd = &cobra.Command{
	Use:   "list",
	Short: "List pooled accounts and their remaining daily quota",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		jsonOut, _ := cmd.Flags().GetBool("json")
		noCheck, _ := cmd.Flags().GetBool("no-check")
		result, err := collectAccountList(!noCheck)
		if err != nil {
			return err
		}
		if jsonOut {
			return printJSONTo(cmd.OutOrStdout(), result)
		}
		printAccountList(cmd.OutOrStdout(), result)
		return nil
	},
}

// collectAccountList loads every saved account and, when check is true, asks
// each one for its profile so the quota is fresh rather than remembered.
func collectAccountList(check bool) (accountListResult, error) {
	names, err := config.ListAccountNames()
	if err != nil {
		return accountListResult{}, err
	}
	active := selectedAccountName()
	result := accountListResult{Accounts: make([]accountInfo, 0, len(names))}
	for _, name := range names {
		row := accountInfo{Name: name, Active: name == active}
		if err := fillAccountInfo(&row, check); err != nil {
			row.Error = err.Error()
		}
		if row.Error == "" && row.QuotaKnown {
			result.TotalRemaining += row.DailyRemaining
		}
		result.Accounts = append(result.Accounts, row)
	}
	return result, nil
}

// fillAccountInfo fills row from the saved session of row.Name. With check
// false it only verifies that a session exists, without network access.
func fillAccountInfo(row *accountInfo, check bool) error {
	session, err := config.LoadAccountSession(row.Name)
	if err != nil {
		return err
	}
	if len(session.Cookies) == 0 {
		return errNotLoggedIn
	}
	if !check {
		return nil
	}
	c, err := clientFromSession(session)
	if err != nil {
		return err
	}
	profile, err := c.GetProfile()
	if err != nil {
		return err
	}
	row.Email = profile.Email
	row.ID = profile.ID
	row.DailyAmount = profile.DailyAmount
	row.DailyAllowed = profile.DailyAllowed
	row.DailyRemaining = profile.DailyRemaining
	row.QuotaKnown = profile.QuotaKnown
	return nil
}

func printAccountList(w io.Writer, result accountListResult) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, " \tNAME\tEMAIL\tREMAINING\tSTATUS")
	for _, row := range result.Accounts {
		mark := " "
		if row.Active {
			mark = "*"
		}
		remaining := "?"
		status := "quota not checked"
		switch {
		case row.Error != "":
			status = "error: " + row.Error
		case row.QuotaKnown:
			remaining = fmt.Sprintf("%d / %d", row.DailyRemaining, row.DailyAllowed)
			status = "ok"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", mark, row.Name, row.Email, remaining, status)
	}
	tw.Flush()
	fmt.Fprintf(w, "Total remaining: %d\n", result.TotalRemaining)
}

var accountRemoveCmd = &cobra.Command{
	Use:   "remove <name>",
	Short: "Remove an account from the pool",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		if name == config.DefaultAccountName {
			return fmt.Errorf("the default account is removed with `zlib logout`")
		}
		if !config.ValidAccountName(name) {
			return invalidAccountNameError(name)
		}
		removed, err := config.RemoveAccountSession(name)
		if err != nil {
			return err
		}
		if !removed {
			return fmt.Errorf("account %q is not saved", name)
		}
		if cfg, err := config.LoadConfig(); err == nil && cfg.ActiveAccount == name {
			if err := config.UpdateConfig(func(c *config.Config) { c.ActiveAccount = "" }); err != nil {
				return err
			}
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Removed pool account %q\n", name)
		return nil
	},
}

var accountUseCmd = &cobra.Command{
	Use:   "use <name>",
	Short: "Make an account the one ordinary commands use",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		active := ""
		if name != config.DefaultAccountName {
			if !config.ValidAccountName(name) {
				return invalidAccountNameError(name)
			}
			session, err := config.LoadAccountSession(name)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("account %q is not saved; add it with `zlib account add %s`", name, name)
				}
				return err
			}
			if len(session.Cookies) == 0 {
				return fmt.Errorf("account %q has no saved session; add it again", name)
			}
			active = name
		}
		if err := config.UpdateConfig(func(c *config.Config) { c.ActiveAccount = active }); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Active account: %s\n", name)
		return nil
	},
}

func invalidAccountNameError(name string) error {
	if name == config.DefaultAccountName {
		return fmt.Errorf("account name %q is reserved for `zlib login`; pick another name", name)
	}
	return fmt.Errorf("invalid account name %q: use letters, digits, '-', '_' or '.', not starting with punctuation", name)
}

func init() {
	addLoginFlags(accountAddCmd)
	accountListCmd.Flags().Bool("json", false, "Print the accounts as JSON")
	accountListCmd.Flags().Bool("no-check", false, "Skip fetching each account's profile and quota")
	accountCmd.AddCommand(accountAddCmd)
	accountCmd.AddCommand(accountListCmd)
	accountCmd.AddCommand(accountRemoveCmd)
	accountCmd.AddCommand(accountUseCmd)
}

// addLoginFlags registers the login credential flags shared by `zlib login`
// and `zlib account add`.
func addLoginFlags(cmd *cobra.Command) {
	cmd.Flags().String("email", "", "Account email")
	cmd.Flags().String("password", "", "Account password")
	cmd.Flags().String("cookies", "", "Import a Netscape cookie file")
	cmd.Flags().String("domain", "", "Login domain (falls back to $ZLIB_DOMAIN)")
}
