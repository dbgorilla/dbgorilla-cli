package cmd

import (
	"errors"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/dbgorilla/dbgorilla-cli/internal/config"
	"github.com/spf13/cobra"
)

func loginTestCmd() *cobra.Command {
	c := &cobra.Command{}
	c.Flags().String("api-url", "", "")
	c.Flags().Bool("insecure", false, "")
	c.Flags().String("mode", "", "")
	c.Flags().String("organization", "", "")
	c.Flags().String("tenant", "", "")
	c.Flags().String("account", "", "")
	c.Flags().Bool("verbose", false, "")
	return c
}

const deviceConfigPath = "/api/v0_1/auth/keycloak/device-config"
const tokenPath = "/api/v0_1/auth/token"

func TestFirstNonEmpty(t *testing.T) {
	if got := firstNonEmpty("", "", "third"); got != "third" {
		t.Errorf("got %q", got)
	}
	if got := firstNonEmpty("", ""); got != "" {
		t.Errorf("all-empty should be empty, got %q", got)
	}
	if got := firstNonEmpty("first", "second"); got != "first" {
		t.Errorf("got %q", got)
	}
}

func TestRunLogin_UnknownMode(t *testing.T) {
	isolate(t)
	c := loginTestCmd()
	mustSet(t, c, "api-url", "https://dep.example")
	_ = c.Flags().Set("mode", "bogus")
	err := runLogin(c, nil)
	if err == nil || !strings.Contains(err.Error(), "unknown mode") {
		t.Fatalf("err=%v", err)
	}
}

// Login with nothing configured no longer errors -- it resolves the built-in
// production default and proceeds. That resolution is covered by
// TestRequireAPIURL and the config package tests; exercising it here would
// hit the real production endpoint.

func TestRunLogin_SSOModeDeviceConfigUnavailable(t *testing.T) {
	isolate(t)
	srv := statusServer(t, 404, "") // device-config not exposed
	defer srv.Close()
	c := loginTestCmd()
	mustSet(t, c, "api-url", srv.URL)
	_ = c.Flags().Set("mode", "sso")
	var err error
	_ = capture(t, func() { err = runLogin(c, nil) })
	if err == nil {
		t.Fatal("expected device flow to fail when device-config is 404")
	}
}

func TestRunLogin_AutoDetectFallsBackToPassword(t *testing.T) {
	isolate(t)
	srv := routingServer(t, map[string]resp{
		deviceConfigPath: {404, ""}, // no SSO -> auto-detect picks password
		tokenPath:        {200, `{"access_token":"tok","refresh_token":"r","expires_in":3600}`},
		authPath: {200,
			`{"email":"dev@acme.com","organization":"Acme","id":"u-1","tenant_id":"t-9","role":"admin"}`},
	})
	defer srv.Close()
	setStdin(t, "s3cret\n") // password prompt (tenant/account come from flags)
	c := loginTestCmd()
	mustSet(t, c, "api-url", srv.URL)
	_ = c.Flags().Set("tenant", "acme")
	_ = c.Flags().Set("account", "dev")
	var err error
	out := capture(t, func() { err = runLogin(c, nil) })
	if err != nil {
		t.Fatalf("err=%v\n%s", err, out)
	}
	if !strings.Contains(out, "Signed in as dev@acme.com  (org: Acme)") {
		t.Errorf("out=%q", out)
	}
	// The organization's id is not what a person came to read, so the
	// success line must not carry it.
	if strings.Contains(out, "t-9") {
		t.Errorf("sign-in line leaked the organization id: %q", out)
	}
	// Login should persist the resolved api-url for subsequent commands.
	if cfg, _ := config.LoadUser(); cfg.API.URL != srv.URL {
		t.Errorf("api-url not persisted, cfg=%+v", cfg)
	}
}

// The counterpart to the assertion above: the ids are not gone, just not in
// the way. Someone who wants them on sign-in asks for them.
func TestRunLogin_VerboseAddsTheIdentifiers(t *testing.T) {
	isolate(t)
	srv := routingServer(t, map[string]resp{
		deviceConfigPath: {404, ""},
		tokenPath:        {200, `{"access_token":"tok","refresh_token":"r","expires_in":3600}`},
		authPath: {200,
			`{"email":"dev@acme.com","organization":"Acme","id":"u-1","tenant_id":"t-9","role":"admin"}`},
	})
	defer srv.Close()
	setStdin(t, "s3cret\n")
	c := loginTestCmd()
	mustSet(t, c, "api-url", srv.URL)
	_ = c.Flags().Set("tenant", "acme")
	_ = c.Flags().Set("account", "dev")
	mustSet(t, c, "verbose", "true")
	var err error
	out := capture(t, func() { err = runLogin(c, nil) })
	if err != nil {
		t.Fatalf("err=%v\n%s", err, out)
	}
	for _, want := range []string{"role:", "admin", "user-id:", "u-1", "org-id:", "t-9"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
}

func TestRunLogin_PasswordAuthFailure(t *testing.T) {
	isolate(t)
	srv := routingServer(t, map[string]resp{
		tokenPath: {401, ""},
	})
	defer srv.Close()
	setStdin(t, "wrongpw\n")
	c := loginTestCmd()
	mustSet(t, c, "api-url", srv.URL)
	_ = c.Flags().Set("mode", "password")
	_ = c.Flags().Set("tenant", "acme")
	_ = c.Flags().Set("account", "dev")
	var err error
	_ = capture(t, func() { err = runLogin(c, nil) })
	if err == nil || !strings.Contains(err.Error(), "sign-in failed") {
		t.Fatalf("err=%v", err)
	}
}

func TestRunLogin_WarnsOnPersistedInsecure(t *testing.T) {
	isolate(t)
	cfg := &config.Config{}
	cfg.API.Insecure = true
	if err := cfg.SaveUser(); err != nil {
		t.Fatal(err)
	}
	srv := statusServer(t, 404, "")
	defer srv.Close()
	c := loginTestCmd()
	mustSet(t, c, "api-url", srv.URL)
	_ = c.Flags().Set("mode", "sso") // will fail after the warning; we only assert the warning
	out := capture(t, func() { _ = runLogin(c, nil) })
	if !strings.Contains(out, "persisted `insecure = true`") {
		t.Errorf("expected persisted-insecure warning:\n%s", out)
	}
}

func TestPersistLoginState(t *testing.T) {
	t.Run("saves api-url on fresh config", func(t *testing.T) {
		isolate(t)
		out := capture(t, func() { persistLoginState("https://dep.example", false, false) })
		if !strings.Contains(out, "Saved api-url to") {
			t.Errorf("out=%q", out)
		}
		if cfg, _ := config.LoadUser(); cfg.API.URL != "https://dep.example" {
			t.Errorf("cfg=%+v", cfg)
		}
	})

	t.Run("saves insecure when flag explicitly set", func(t *testing.T) {
		isolate(t)
		out := capture(t, func() { persistLoginState("https://dep.example", true, true) })
		if !strings.Contains(out, "insecure=true") {
			t.Errorf("out=%q", out)
		}
		if cfg, _ := config.LoadUser(); !cfg.API.Insecure {
			t.Errorf("insecure not persisted, cfg=%+v", cfg)
		}
	})

	t.Run("no write when nothing changed", func(t *testing.T) {
		isolate(t)
		cfg := &config.Config{}
		cfg.API.URL = "https://dep.example"
		if err := cfg.SaveUser(); err != nil {
			t.Fatal(err)
		}
		out := capture(t, func() { persistLoginState("https://dep.example", false, false) })
		if strings.Contains(out, "Saved") {
			t.Errorf("should not re-save unchanged config:\n%s", out)
		}
	})
}

// A deployment with a browser sign-in link still signs an email-and-password
// account in with its password: naming the organization picks password mode
// without asking, and never sends the user to a page that cannot know them.
func TestRunLogin_OrganizationFlagPicksPasswordOverSSO(t *testing.T) {
	isolate(t)
	srv := routingServer(t, map[string]resp{
		deviceConfigPath: {200, `{"device_authorization_endpoint":"https://idp.example/device","token_endpoint":"https://idp.example/token","client_id":"cli","verification_uri":"https://idp.example/device"}`},
		tokenPath:        {200, `{"access_token":"tok","refresh_token":"r","expires_in":3600}`},
		authPath:         {200, `{"email":"dev@acme.com","organization":"Acme","id":"u-1","tenant_id":"t-9","role":"admin"}`},
	})
	defer srv.Close()
	setStdin(t, "s3cret\n")
	c := loginTestCmd()
	mustSet(t, c, "api-url", srv.URL)
	mustSet(t, c, "organization", "Acme")
	mustSet(t, c, "account", "dev@acme.com")
	var err error
	out := capture(t, func() { err = runLogin(c, nil) })
	if err != nil {
		t.Fatalf("err=%v\n%s", err, out)
	}
	if !strings.Contains(out, "Signed in as dev@acme.com") {
		t.Errorf("out=%q", out)
	}
}

func TestChooseSignInMode(t *testing.T) {
	orig := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = orig })

	stdinIsTerminal = func() bool { return false }
	if got := chooseSignInMode(loginTestCmd()); got != "sso" {
		t.Errorf("no terminal, no flags: got %q, want sso", got)
	}
	c := loginTestCmd()
	mustSet(t, c, "tenant", "Acme")
	if got := chooseSignInMode(c); got != "password" {
		t.Errorf("--tenant: got %q, want password", got)
	}
}

// In a terminal the user is asked how they signed up; the answer decides
// which sign-in runs.
func TestChooseSignInModeAsks(t *testing.T) {
	for answer, want := range map[string]string{"2\n": "password", "1\n": "sso"} {
		asTerminal(t, answer)
		if got := chooseSignInMode(loginTestCmd()); got != want {
			t.Errorf("answer %q: got %q, want %q", answer, got, want)
		}
	}
}

// If the question cannot be answered (the input fails), browser sign-in runs,
// as it does without a terminal.
func TestChooseSignInModeUnanswered(t *testing.T) {
	asTerminal(t, "")
	formIO.in = iotest.ErrReader(errors.New("input closed"))
	if got := chooseSignInMode(loginTestCmd()); got != "sso" {
		t.Errorf("got %q, want sso", got)
	}
}
