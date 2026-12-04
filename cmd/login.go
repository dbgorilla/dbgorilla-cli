package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/charmbracelet/huh"
	"github.com/dbgorilla/dbgorilla-cli/internal/api"
	"github.com/dbgorilla/dbgorilla-cli/internal/auth"
	"github.com/dbgorilla/dbgorilla-cli/internal/config"
	"github.com/dbgorilla/dbgorilla-cli/internal/httpx"
	"github.com/dbgorilla/dbgorilla-cli/internal/style"
	"github.com/spf13/cobra"
)

func init() {
	loginCmd.Flags().String("mode", "", "Force auth mode: sso (Keycloak device flow) or password (internal). Auto-detect if omitted.")
	loginCmd.Flags().String("organization", "", "Organization name exactly as on the sign-up form, capitals included (password mode; prompted if omitted)")
	loginCmd.Flags().String("tenant", "", "Old name for --organization")
	_ = loginCmd.Flags().MarkHidden("tenant")
	loginCmd.Flags().String("account", "", "Username or email (password mode; prompted if omitted)")
	loginCmd.Flags().BoolP("verbose", "v", false, "Also show the role and the internal user/organization ids on success")
	rootCmd.AddCommand(loginCmd)
}

var loginCmd = &cobra.Command{
	Use:   "login",
	Short: "Sign in to DBGorilla",
	Long: `Signs in to a DBGorilla deployment and stores tokens in the OS keychain.

How you sign in depends on how you signed up:
  - Google, GitHub or GitLab: a browser sign-in link and code.
  - Email and password: your organization name (as on the sign-up form),
    your username or email, and your password.

In a terminal, login asks which one you use. Skip the question with
--mode sso (browser) or --mode password. Passing --organization or
--account also picks password mode.`,
	RunE: runLogin,
}

func runLogin(cmd *cobra.Command, _ []string) error {
	apiURL, err := requireAPIURL(cmd)
	if err != nil {
		return err
	}
	insecure := resolveInsecure(cmd)
	// Track whether --insecure was explicitly passed on this invocation
	// (vs. inherited from config). Only an explicit pass triggers persisting
	// it -- inherited insecure means "already in config, don't re-write."
	insecureFlagSet := cmd.Flags().Changed("insecure")
	insecureFlagVal, _ := cmd.Flags().GetBool("insecure")

	// If insecure was loaded from config (not explicitly set on the command
	// line), print a visible warning so the user doesn't forget they're
	// silently skipping TLS verification across every call.
	if insecure && !insecureFlagSet {
		fmt.Fprintln(os.Stderr, style.Warn(
			"warning: TLS verification disabled via persisted `insecure = true` in config.\n"+
				"         Run `dbgorilla config unset insecure` to turn off, or pass --insecure=false to override."))
	}

	// Honor Ctrl-C through the device-flow polling loop.
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	mode, _ := cmd.Flags().GetString("mode")
	// Auto-detect keeps the config it discovered. Probing and then discarding
	// it meant the device flow re-fetched and re-validated the same endpoints,
	// so every endpoint warning printed twice on the first command a new user
	// runs -- alarm fatigue on exactly the warning that should be read.
	var deviceCfg *auth.DeviceConfig
	if mode == "" {
		cfg, err := auth.DiscoverDeviceConfig(ctx, apiURL, insecure)
		switch {
		case err == nil:
			deviceCfg, mode = cfg, chooseSignInMode(cmd)
		case reachedTheAPI(err):
			// The deployment answered and has no SSO. Password mode is right.
			mode = "password"
		default:
			// We never reached the API -- a stale URL redirecting elsewhere, or
			// something that is not the API answering. Falling through to a
			// password prompt would ask for credentials on behalf of a
			// deployment we could not find, and would bury the one error that
			// says how to fix it.
			return err
		}
	}

	switch mode {
	case "sso":
		fmt.Println(style.Info("Signing in through your browser (Google, GitHub or GitLab)..."))
		fmt.Println("  The browser page only accepts Google, GitHub and GitLab accounts.")
		fmt.Println("  Signed up with an email and a password? Press Ctrl-C, then run:")
		fmt.Println("    dbgorilla login --organization \"<organization name>\" --account <email>")
		fmt.Println("  The organization name must match the sign-up form exactly, capitals included.")
		fmt.Println("  Type the password when asked, or send it on standard input:")
		fmt.Printf("%s\n", `    printf '%s\n' "$PASSWORD" | dbgorilla login --organization "<organization name>" --account <email>`)
		var err error
		if deviceCfg == nil {
			// --mode sso was forced, so nothing has been discovered yet.
			_, err = auth.LoginDevice(ctx, apiURL, insecure)
		} else {
			_, err = auth.LoginDeviceWithConfig(ctx, deviceCfg, insecure)
		}
		if err != nil {
			return err
		}
	case "password":
		tenant, _ := cmd.Flags().GetString("organization")
		if tenant == "" {
			tenant, _ = cmd.Flags().GetString("tenant")
		}
		account, _ := cmd.Flags().GetString("account")
		creds, err := auth.PromptCredentials(ctx, auth.PasswordCredentials{Tenant: tenant, Account: account})
		if err != nil {
			return err
		}
		if _, err := auth.LoginPassword(apiURL, insecure, creds); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown mode %q (expected sso or password)", mode)
	}

	// Print identity on success. Best-effort: if /auth/user fails for any
	// reason we still consider login a success (tokens did store).
	client := newAPIClient(cmd)
	body, status, err := client.Get("/api/v0_1/auth/user")
	if err != nil || status != http.StatusOK {
		fmt.Fprintln(os.Stderr, "Signed in (could not fetch identity).")
		return nil
	}
	var u api.UserInfo
	if err := json.Unmarshal(body, &u); err != nil {
		fmt.Fprintln(os.Stderr, "Signed in.")
		return nil
	}
	fmt.Printf("%s\n", style.Success("✓ Signed in as "+describeIdentity(u)))
	if verbose, _ := cmd.Flags().GetBool("verbose"); verbose {
		printIdentityDetail(cmd.OutOrStdout(), u, "  ")
	}

	// Persist URL + insecure so subsequent commands don't need the flags.
	// This is the DevUX fix for "I logged in but still have to specify
	// --api-url every time." Only writes when something actually changes.
	persistLoginState(apiURL, insecureFlagSet, insecureFlagVal)
	return nil
}

// persistLoginState saves the resolved api-url (and, if --insecure was
// explicitly passed, the insecure flag) into the user config. Best-effort:
// failures print a warning but do not fail login.
func persistLoginState(apiURL string, insecureFlagSet, insecureFlagVal bool) {
	cfg, _ := config.LoadUser()
	changed := false

	if cfg.API.URL != apiURL {
		cfg.API.URL = apiURL
		changed = true
	}
	// Only persist insecure when the flag was explicitly set on this
	// invocation. --insecure=true -> persist true; --insecure=false ->
	// persist false (turns off any prior insecure state).
	if insecureFlagSet && cfg.API.Insecure != insecureFlagVal {
		cfg.API.Insecure = insecureFlagVal
		changed = true
	}

	if !changed {
		return
	}
	if err := cfg.SaveUser(); err != nil {
		fmt.Fprintf(os.Stderr, "Note: signed in, but could not save config: %v\n", err)
		return
	}
	path, _ := config.UserConfigPath()
	// One-line confirmation -- enough to make "I just stopped having to pass
	// --api-url" obvious without becoming chatty. The TLS-specific guidance
	// lives in `dbgorilla setup-ide` which is where Claude Code actually
	// connects to the MCP server.
	if insecureFlagSet && insecureFlagVal {
		fmt.Printf("  Saved api-url and insecure=true to %s\n", path)
	} else {
		fmt.Printf("  Saved api-url to %s\n", path)
	}
}

// firstNonEmpty returns the first non-empty string. Used by login + whoami
// to fall back from email to username when one is missing.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// chooseSignInMode picks between the browser link and password sign-in on a
// deployment that offers both. Email-and-password accounts live in the
// DBGorilla database, not in the identity provider behind the browser link,
// so sending them to that page can only fail.
func chooseSignInMode(cmd *cobra.Command) string {
	for _, f := range []string{"organization", "tenant", "account"} {
		if v, _ := cmd.Flags().GetString(f); v != "" {
			return "password"
		}
	}
	if !stdinIsTerminal() {
		return "sso"
	}
	// Name both ways of signing up side by side. A yes/no about passwords
	// read as a formality, and its default sent password accounts to the
	// browser page, which cannot sign them in.
	// Left unanswered (Ctrl-C, closed input), the choice stays at the browser,
	// which is what runs without a terminal too.
	mode := "sso"
	_ = runForm(huh.NewSelect[string]().
		Title("How did you sign up for DBGorilla?").
		Options(
			huh.NewOption("With Google, GitHub or GitLab (opens a browser link)", "sso"),
			huh.NewOption("With an email address and a password", "password"),
		).
		Value(&mode))
	return mode
}

// reachedTheAPI reports whether a failed device-config lookup still tells us
// the configured deployment answered as itself. A 404 means "this deployment
// has no SSO", and dropping to password mode is correct. A refused cross-host
// redirect, a web page where JSON belongs, or a connection that never landed
// mean the API was never reached, and the user needs to see why rather than be
// handed a password prompt on behalf of a deployment we could not find.
func reachedTheAPI(err error) bool {
	var crossHost *httpx.CrossHostRedirectError
	if errors.As(err, &crossHost) {
		return false
	}
	return !errors.Is(err, auth.ErrAPIUnreachable)
}
