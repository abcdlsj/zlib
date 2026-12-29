package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
	"github.com/spf13/cobra"
)

// poolClientForSession builds the client of one pooled account. It is a
// variable only so tests can point saved sessions at a fixture server.
var poolClientForSession = clientFromSession

// poolMember is one account in the download pool. remaining is the number of
// downloads its daily quota still allows; -1 means unknown, which is treated
// as usable until the server refuses a download.
type poolMember struct {
	name      string
	client    *zlib.Client
	remaining int
	used      int
	err       string
}

// poolItemResult is one book of `zlib download --pool --json`.
type poolItemResult struct {
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Path    string `json:"path,omitempty"`
	Size    int64  `json:"size,omitempty"`
	Account string `json:"account,omitempty"`
	Error   string `json:"error,omitempty"`
}

// poolAccountResult reports how much of each account's quota the run used.
type poolAccountResult struct {
	Name      string `json:"name"`
	Used      int    `json:"used"`
	Remaining int    `json:"remaining"`
	Error     string `json:"error,omitempty"`
}

// poolResult is the `zlib download --pool --json` document.
type poolResult struct {
	Results    []poolItemResult    `json:"results"`
	Accounts   []poolAccountResult `json:"accounts"`
	Downloaded int                 `json:"downloaded"`
	Failed     int                 `json:"failed"`
}

// loadPoolMembers builds one member per saved account, default first. Accounts
// whose session is missing or unusable are kept with err set, so the summary
// can say why they were skipped.
func loadPoolMembers() ([]*poolMember, error) {
	names, err := config.ListAccountNames()
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, errNotLoggedIn
	}
	members := make([]*poolMember, 0, len(names))
	for _, name := range names {
		member := &poolMember{name: name, remaining: -1}
		session, err := config.LoadAccountSession(name)
		if err != nil {
			member.err = err.Error()
			members = append(members, member)
			continue
		}
		if len(session.Cookies) == 0 {
			member.err = "not logged in"
			members = append(members, member)
			continue
		}
		client, err := poolClientForSession(session)
		if err != nil {
			member.err = err.Error()
			members = append(members, member)
			continue
		}
		member.client = client
		members = append(members, member)
	}
	return members, nil
}

// refreshPoolQuota asks every usable account for its current profile so the
// run starts from the real remaining quota rather than a guess.
func refreshPoolQuota(members []*poolMember) {
	for _, member := range members {
		if member.err != "" || member.client == nil {
			continue
		}
		profile, err := member.client.GetProfile()
		if err != nil {
			member.err = err.Error()
			continue
		}
		if !profile.QuotaKnown {
			member.remaining = -1
			continue
		}
		member.remaining = profile.DailyRemaining
	}
}

// pickPoolMember returns the first usable account with quota left, or nil.
func pickPoolMember(members []*poolMember) *poolMember {
	for _, member := range members {
		if member.err != "" || member.client == nil || member.remaining == 0 {
			continue
		}
		return member
	}
	return nil
}

// isQuotaExhaustedError reports whether err is the server refusing a download
// because the account's daily quota is used up. EAPI answers with a message
// such as "daily limit reached" and the CLI carries it verbatim, so the check
// matches those phrases rather than a status code.
func isQuotaExhaustedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, phrase := range []string{
		"daily limit",
		"download limit",
		"limit reached",
		"limit exceeded",
		"quota",
		"too many downloads",
	} {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	return false
}

// runPoolDownload downloads each ID in order using the first pooled account
// that still has quota. When an account turns out to be exhausted mid-run the
// same ID is retried on the next account; other failures mark the ID failed
// without touching the remaining accounts.
func runPoolDownload(cmd *cobra.Command, ids []string, dir string, noEmbed, jsonOut bool) error {
	members, err := loadPoolMembers()
	if err != nil {
		return err
	}
	if dir == "" {
		dir, err = defaultDownloadDirectory()
		if err != nil {
			return err
		}
	}
	status := cmd.ErrOrStderr()
	refreshPoolQuota(members)

	result := poolResult{Results: make([]poolItemResult, 0, len(ids))}
	outOfQuota := false
	for _, id := range ids {
		item := poolItemResult{ID: id}
		if outOfQuota {
			item.Error = "no pooled account has daily quota left"
			result.Results = append(result.Results, item)
			result.Failed++
			continue
		}
		var lastErr error
		for range members {
			member := pickPoolMember(members)
			if member == nil {
				break
			}
			dm, err := downloadWithPoolMember(id, dir, member, noEmbed, status)
			if err == nil {
				item.OK = true
				item.Path = dm.savedPath
				item.Size = dm.savedSize
				item.Account = member.name
				member.used++
				if member.remaining > 0 {
					member.remaining--
				}
				if !jsonOut {
					fmt.Fprintf(cmd.OutOrStdout(), "%s %s saved to %s (%d bytes) via account %s\n",
						colorGreen(symbolSuccess), id, dm.savedPath, dm.savedSize, member.name)
				}
				break
			}
			if errors.Is(err, errCancelled) {
				return errCancelled
			}
			lastErr = err
			if !isQuotaExhaustedError(err) {
				break
			}
			// The quota check may have been stale; stop using this account for
			// the rest of the run and retry the ID on the next one.
			member.remaining = 0
			fmt.Fprintf(status, "Account %s has no quota left; trying the next account\n", member.name)
		}
		if !item.OK {
			if lastErr == nil {
				lastErr = errors.New("no pooled account has daily quota left")
				outOfQuota = true
			}
			item.Error = lastErr.Error()
			result.Failed++
			if !jsonOut {
				fmt.Fprintf(status, "%s %s failed: %s\n", colorRed(symbolError), id, safeText(lastErr.Error()))
			}
		}
		result.Results = append(result.Results, item)
	}

	result.Downloaded = len(ids) - result.Failed
	for _, member := range members {
		result.Accounts = append(result.Accounts, poolAccountResult{
			Name:      member.name,
			Used:      member.used,
			Remaining: member.remaining,
			Error:     member.err,
		})
	}
	if jsonOut {
		if err := printJSONTo(cmd.OutOrStdout(), result); err != nil {
			return err
		}
	} else {
		printPoolSummary(cmd.OutOrStdout(), result)
	}
	if result.Failed > 0 {
		return fmt.Errorf("%d of %d downloads failed", result.Failed, len(ids))
	}
	return nil
}

// downloadWithPoolMember runs the plain download flow for one ID through one
// pooled account.
func downloadWithPoolMember(id, dir string, member *poolMember, noEmbed bool, status io.Writer) (downloadModel, error) {
	fmt.Fprintf(status, "Using account %s\n", member.name)
	m := newDownloadModel(id, dir, member.client)
	m.noEmbed = noEmbed
	dm, err := m.runPlain(status)
	if err != nil {
		return downloadModel{}, err
	}
	if dm.state == stateCancelled {
		return downloadModel{}, errCancelled
	}
	if dm.err != nil {
		return downloadModel{}, dm.err
	}
	return dm, nil
}

func printPoolSummary(w io.Writer, result poolResult) {
	fmt.Fprintf(w, "Downloaded %d of %d (%d failed)\n", result.Downloaded, len(result.Results), result.Failed)
	for _, account := range result.Accounts {
		remaining := "unknown"
		if account.Remaining >= 0 {
			remaining = fmt.Sprintf("%d", account.Remaining)
		}
		status := ""
		if account.Error != "" {
			status = " (skipped: " + account.Error + ")"
		}
		fmt.Fprintf(w, "  %s: used %d, remaining %s%s\n", account.Name, account.Used, remaining, status)
	}
}
