package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dbgorilla/dbgorilla-cli/internal/auth"
)

// Auto-detect chooses SSO when the device-config endpoint is present. We stop
// the flow at the device-authorization step (400) to keep the test fast while
// still exercising the auto-detect -> sso branch.
func TestRunLogin_AutoDetectChoosesSSO(t *testing.T) {
	isolate(t)
	mux := http.NewServeMux()
	mux.HandleFunc(deviceConfigPath, func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		w.WriteHeader(200)
		_, _ = io.WriteString(w, `{"device_authorization_endpoint":"`+base+`/device",`+
			`"token_endpoint":"`+base+`/token","client_id":"c"}`)
	})
	mux.HandleFunc("/device", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(400) // device authorization refused -> flow ends quickly
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := loginTestCmd()
	mustSet(t, c, "api-url", srv.URL)
	mustSet(t, c, "insecure", "true") // allow the http device endpoints
	var err error
	out := capture(t, func() { err = runLogin(c, nil) })
	if err == nil {
		t.Fatal("expected the SSO device flow to fail at authorization")
	}
	if !strings.Contains(out, "Signing in through your browser") {
		t.Errorf("auto-detect should have selected SSO mode:\n%s", out)
	}
}

// A coding agent running login with no flags lands on the browser link. Before
// that link, the output must hand an email-and-password account the command to
// run in its own terminal; the link itself cannot sign such an account in.
func TestRunLogin_BrowserLinkNoteComesFirst(t *testing.T) {
	isolate(t)
	t.Setenv("PATH", "") // the flow tries to open a browser; give it nothing to open
	mux := http.NewServeMux()
	mux.HandleFunc(deviceConfigPath, func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		_, _ = io.WriteString(w, `{"device_authorization_endpoint":"`+base+`/device",`+
			`"token_endpoint":"`+base+`/token","client_id":"c"}`)
	})
	mux.HandleFunc("/device", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"device_code":"d","user_code":"WXYZ-1234",`+
			`"verification_uri":"https://idp.example/device","expires_in":30,"interval":0}`)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"error":"access_denied"}`) // the person declined: flow ends
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := loginTestCmd()
	mustSet(t, c, "api-url", srv.URL)
	mustSet(t, c, "insecure", "true")
	var err error
	out := capture(t, func() { err = runLogin(c, nil) })
	if err == nil {
		t.Fatal("expected a declined browser sign-in to fail")
	}
	note := strings.Index(out, auth.PasswordSignInCommand("", ""))
	link := strings.Index(out, "https://idp.example/device")
	if note < 0 || link < 0 || note > link {
		t.Fatalf("want the password command (at %d) before the browser link (at %d):\n%s", note, link, out)
	}
	if !strings.Contains(out, "own terminal") || strings.Contains(out, "standard input") {
		t.Errorf("the note should say to use your own terminal and never suggest piping:\n%s", out)
	}
}

// The case a coding agent hits: organization and account given as flags, no
// terminal, nothing on standard input. The command must fail (exit status 1
// from main), send no sign-in request, and print the command with the user's
// own values, shell-quoted, to run in their own terminal.
func TestExecute_AgentPasswordLoginWithoutTerminal(t *testing.T) {
	isolate(t)
	var signIns atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc(deviceConfigPath, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404) // a deployment without browser sign-in: password only
	})
	mux.HandleFunc(tokenPath, func(w http.ResponseWriter, _ *http.Request) {
		signIns.Add(1)
		w.WriteHeader(401)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	origIn := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() { os.Stdin = origIn })

	rootCmd.SetArgs([]string{"--api-url", srv.URL, "--insecure", "login",
		"--organization", "Acme Corp", "--account", "ana@acme.example"})
	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		// Cobra keeps flag values on the shared command tree; later tests
		// must not inherit this one's.
		for _, f := range []string{"organization", "account"} {
			_ = loginCmd.Flags().Set(f, "")
		}
		_ = rootCmd.PersistentFlags().Set("api-url", "")
		_ = rootCmd.PersistentFlags().Set("insecure", "false")
	})
	var execErr error
	out := capture(t, func() { execErr = Execute() })

	if execErr == nil {
		t.Fatalf("Execute returned nil, so main would exit 0:\n%s", out)
	}
	if n := signIns.Load(); n != 0 {
		t.Errorf("%d sign-in request(s) sent without a password", n)
	}
	want := `dbgorilla login --organization 'Acme Corp' --account 'ana@acme.example'`
	if !strings.Contains(out, "missing password") || !strings.Contains(out, want) {
		t.Errorf("want the missing password named and %s in:\n%s", want, out)
	}
}

// A 200 /auth/user body that is not valid UserInfo JSON must not fail login.
func TestRunLogin_SignedInIdentityUnparseable(t *testing.T) {
	isolate(t)
	srv := routingServer(t, map[string]resp{
		tokenPath: {200, `{"access_token":"tok","expires_in":3600}`},
		authPath:  {200, `"a bare json string, not a user object"`},
	})
	defer srv.Close()
	setStdin(t, "pw\n")
	c := loginTestCmd()
	mustSet(t, c, "api-url", srv.URL)
	_ = c.Flags().Set("mode", "password")
	_ = c.Flags().Set("tenant", "acme")
	_ = c.Flags().Set("account", "dev")
	var err error
	out := capture(t, func() { err = runLogin(c, nil) })
	if err != nil {
		t.Fatalf("login should succeed despite unparseable identity, err=%v", err)
	}
	if !strings.Contains(out, "Signed in.") {
		t.Errorf("out=%q", out)
	}
}
