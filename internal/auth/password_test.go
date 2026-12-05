package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	keyring "github.com/zalando/go-keyring"
)

// withStdin replaces os.Stdin with a temp file holding content and restores
// it afterwards. A regular file is not a tty, so readPassword takes its
// non-interactive line-read branch (no pty needed).
func withStdin(t *testing.T, content string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdin-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() {
		os.Stdin = old
		_ = f.Close()
	})
}

// withBlockingStdin points os.Stdin at the read end of a pipe whose write end
// is never written to or closed during the test -- so a read against it
// blocks indefinitely, exactly like a real interactive prompt waiting on a
// human. Used to exercise ctx cancellation instead of a real read completing.
func withBlockingStdin(t *testing.T) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = old
		_ = w.Close()
		_ = r.Close()
	})
}

// --- PromptCredentials -----------------------------------------------------

func TestPromptCredentials_AllPrefilledReadsNothing(t *testing.T) {
	// stdin left as-is: if the code tried to read, an unexpected read would
	// still succeed against the inherited fd, so guard by using empty stdin.
	withStdin(t, "")
	in := PasswordCredentials{Tenant: "acme", Account: "sysop", Password: "hunter2"}
	got, err := PromptCredentials(context.Background(), in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != in {
		t.Errorf("got %+v, want unchanged %+v", got, in)
	}
}

func TestPromptCredentials_ReadsTenantAndAccountFromStdin(t *testing.T) {
	withStdin(t, "acme\nsysop\n")
	got, err := PromptCredentials(context.Background(), PasswordCredentials{Password: "pw"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Tenant != "acme" || got.Account != "sysop" || got.Password != "pw" {
		t.Errorf("got %+v", got)
	}
}

func TestPromptCredentials_ReadsPasswordFromStdin(t *testing.T) {
	// Only the password is read here, so a single reader touches stdin.
	withStdin(t, "s3cret\n")
	got, err := PromptCredentials(context.Background(), PasswordCredentials{Tenant: "acme", Account: "sysop"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Password != "s3cret" {
		t.Errorf("password = %q, want s3cret", got.Password)
	}
}

func TestPromptCredentials_MissingFieldsError(t *testing.T) {
	// Password prefilled (so readPassword is skipped), but tenant/account read
	// back empty from blank lines -> the "all required" validation fires.
	withStdin(t, "\n\n")
	_, err := PromptCredentials(context.Background(), PasswordCredentials{Password: "pw"})
	if err == nil || !strings.Contains(err.Error(), "missing organization name, username or email") {
		t.Fatalf("err = %v, want the missing fields named", err)
	}
	if !strings.Contains(err.Error(), "your own terminal") {
		t.Errorf("err = %v, want the no-keyboard hint", err)
	}
	if strings.Contains(err.Error(), "standard input") {
		t.Errorf("err = %v: the hint must not suggest piping the password", err)
	}
}

func TestPromptCredentials_EmptyStdinAllFields(t *testing.T) {
	// Nothing prefilled and empty stdin: the tenant prompt hits EOF (returns
	// ""), and the flow ultimately errors out.
	withStdin(t, "")
	if _, err := PromptCredentials(context.Background(), PasswordCredentials{}); err == nil {
		t.Fatal("expected error with no input available")
	}
}

func TestPromptCredentials_PasswordReadErrorPropagates(t *testing.T) {
	// Tenant/account prefilled; empty stdin -> readPassword hits EOF and the
	// error must propagate out of PromptCredentials.
	withStdin(t, "")
	_, err := PromptCredentials(context.Background(), PasswordCredentials{Tenant: "acme", Account: "sysop"})
	if err == nil {
		t.Fatal("expected error when password read hits EOF, got nil")
	}
}

// TestPromptCredentials_CtxCancelDuringPrompt pins the actual bug fix: Ctrl-C
// (modeled here as ctx cancellation, exactly as `dbg login` wires SIGINT via
// signal.NotifyContext) must abort a blocked prompt promptly instead of the
// blocking stdin read silently swallowing it forever.
func TestPromptCredentials_CtxCancelDuringPrompt(t *testing.T) {
	withBlockingStdin(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, err := PromptCredentials(ctx, PasswordCredentials{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("PromptCredentials took %v to return after cancellation, want prompt return", elapsed)
	}
}

// --- LoginPassword ---------------------------------------------------------

func TestLoginPassword_Success(t *testing.T) {
	isolatedConfigDir(t)
	keyring.MockInit()

	var gotBody map[string]string
	var gotContentType, gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v0_1/auth/token" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		gotContentType = r.Header.Get("Content-Type")
		gotAccept = r.Header.Get("Accept")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "at",
			"refresh_token": "rt",
			"expires_in":    3600,
		})
	}))
	defer srv.Close()

	creds := PasswordCredentials{Tenant: "acme", Account: "sysop", Password: "pw"}
	tok, err := LoginPassword(srv.URL, true, creds)
	if err != nil {
		t.Fatalf("LoginPassword: %v", err)
	}
	if tok.AccessToken != "at" || tok.RefreshToken != "rt" {
		t.Errorf("tokens = %+v", tok)
	}
	if tok.IsExpired() {
		t.Error("token with 3600s expiry should not be expired")
	}
	// Request shape.
	if gotContentType != "application/json" || gotAccept != "application/json" {
		t.Errorf("headers content-type=%q accept=%q", gotContentType, gotAccept)
	}
	if gotBody["account"] != "sysop" || gotBody["password"] != "pw" ||
		gotBody["tenant"] != "acme" || gotBody["account_type"] != "USERNAME" {
		t.Errorf("request body = %+v", gotBody)
	}
	// Tokens were persisted.
	stored, err := LoadTokens()
	if err != nil || stored.AccessToken != "at" {
		t.Errorf("stored=%+v err=%v", stored, err)
	}
}

func TestLoginPassword_DefaultsExpiryWhenMissing(t *testing.T) {
	isolatedConfigDir(t)
	keyring.MockInit()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at"}) // no expires_in
	}))
	defer srv.Close()

	tok, err := LoginPassword(srv.URL, true, PasswordCredentials{Tenant: "t", Account: "a", Password: "p"})
	if err != nil {
		t.Fatal(err)
	}
	// Defaulted to ~1h out.
	if got := time.Until(tok.ExpiresAt); got < 59*time.Minute || got > 61*time.Minute {
		t.Errorf("default expiry = %v, want ~1h", got)
	}
}

func TestLoginPassword_AuthFailures(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		status := status
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			defer srv.Close()
			_, err := LoginPassword(srv.URL, true, PasswordCredentials{Tenant: "t", Account: "a", Password: "p"})
			if err == nil || !strings.Contains(err.Error(), "the username or email, or the password is wrong") {
				t.Fatalf("err = %v, want the credential fields named", err)
			}
		})
	}
}

func TestLoginPassword_ErrorWithDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"detail": "backend on fire"})
	}))
	defer srv.Close()
	_, err := LoginPassword(srv.URL, true, PasswordCredentials{Tenant: "t", Account: "a", Password: "p"})
	if err == nil || !strings.Contains(err.Error(), "backend on fire") || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v, want detail + status", err)
	}
}

func TestLoginPassword_ErrorWithoutDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()
	_, err := LoginPassword(srv.URL, true, PasswordCredentials{Tenant: "t", Account: "a", Password: "p"})
	if err == nil || !strings.Contains(err.Error(), "login failed (HTTP 422)") {
		t.Fatalf("err = %v, want generic status error", err)
	}
}

func TestLoginPassword_MalformedSuccessBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{ not json"))
	}))
	defer srv.Close()
	_, err := LoginPassword(srv.URL, true, PasswordCredentials{Tenant: "t", Account: "a", Password: "p"})
	if err == nil || !strings.Contains(err.Error(), "cannot parse token response") {
		t.Fatalf("err = %v, want parse error", err)
	}
}

func TestLoginPassword_MissingAccessToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"refresh_token": "rt"}) // no access_token
	}))
	defer srv.Close()
	_, err := LoginPassword(srv.URL, true, PasswordCredentials{Tenant: "t", Account: "a", Password: "p"})
	if err == nil || !strings.Contains(err.Error(), "missing access_token") {
		t.Fatalf("err = %v, want missing access_token", err)
	}
}

func TestLoginPassword_StoreFails(t *testing.T) {
	// Config dir unresolvable (XDG points at a file) + broken keychain means a
	// successful HTTP login still can't persist -> "cannot store tokens".
	fileAsBase := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(fileAsBase, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", fileAsBase)
	t.Setenv("HOME", fileAsBase)
	keyring.MockInitWithError(errors.New("no keychain"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "expires_in": 3600})
	}))
	defer srv.Close()

	_, err := LoginPassword(srv.URL, true, PasswordCredentials{Tenant: "t", Account: "a", Password: "p"})
	if err == nil || !strings.Contains(err.Error(), "cannot store tokens") {
		t.Fatalf("err = %v, want store failure", err)
	}
}

func TestLoginPassword_BadRequestURL(t *testing.T) {
	// A control character in the API URL fails request construction.
	_, err := LoginPassword("http://bad\n", true, PasswordCredentials{Tenant: "t", Account: "a", Password: "p"})
	if err == nil {
		t.Fatal("expected request-build error for control-char API URL")
	}
}

func TestLoginPassword_Unreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // now nothing is listening

	_, err := LoginPassword(url, true, PasswordCredentials{Tenant: "t", Account: "a", Password: "p"})
	if err == nil || !strings.Contains(err.Error(), "cannot reach") {
		t.Fatalf("err = %v, want cannot reach", err)
	}
}

// Piped input: all three lines arrive in one write. Each prompt used to open
// its own reader, so the first one swallowed the password and the password
// read failed with EOF.
func TestPromptCredentials_AllFieldsFromOnePipe(t *testing.T) {
	withStdin(t, "Acme Inc\ndev@acme.com\ns3cret")
	got, err := PromptCredentials(context.Background(), PasswordCredentials{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Tenant != "Acme Inc" || got.Account != "dev@acme.com" || got.Password != "s3cret" {
		t.Errorf("got %+v", got)
	}
}

func TestLoginPassword_ErrorNamesTheField(t *testing.T) {
	cases := []struct{ detail, want string }{
		{"Organization not found", `no organization named "t"`},
		{"Email not verified", "not verified yet"},
		{"Account deactivated", "Account deactivated"},
		{"The email or password provided is incorrect.", "the username or email, or the password is wrong"},
	}
	for _, tc := range cases {
		t.Run(tc.detail, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"detail":"` + tc.detail + `"}`))
			}))
			defer srv.Close()
			_, err := LoginPassword(srv.URL, true, PasswordCredentials{Tenant: "t", Account: "a", Password: "p"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// The server answers an unverified account with a structured detail.
func TestLoginPassword_UnverifiedEmail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"detail":{"code":"pending_email_verification","verification_mode":"centralized"}}`))
	}))
	defer srv.Close()
	_, err := LoginPassword(srv.URL, true, PasswordCredentials{Tenant: "t", Account: "a", Password: "p"})
	if err == nil || !strings.Contains(err.Error(), "not verified yet") {
		t.Fatalf("err = %v", err)
	}
}

// The case a coding agent hits: organization and account passed as flags, no
// password and no terminal. Sign-in must stop, ask for nothing, and give the
// command with the user's own values to run in their own terminal.
func TestPromptCredentials_AgentWithoutPassword(t *testing.T) {
	withStdin(t, "")
	creds, err := PromptCredentials(context.Background(),
		PasswordCredentials{Tenant: "Acme Corp", Account: "ana@acme.example"})
	if err == nil {
		t.Fatal("expected sign-in to stop without a password")
	}
	if creds.Password != "" {
		t.Errorf("password = %q, want none read", creds.Password)
	}
	msg := err.Error()
	if !strings.Contains(msg, "missing password") {
		t.Errorf("err = %v, want the missing password named", err)
	}
	want := `dbgorilla login --organization 'Acme Corp' --account 'ana@acme.example'`
	if !strings.Contains(msg, want) {
		t.Errorf("err = %v, want the command with the given values: %s", err, want)
	}
	if strings.Contains(msg, "<organization name>") || strings.Contains(msg, "standard input") {
		t.Errorf("err = %v: no placeholders for given values, and no piping", err)
	}
}

func TestPasswordSignInCommand(t *testing.T) {
	if got, want := PasswordSignInCommand("", ""),
		`dbgorilla login --organization "<organization name>" --account <email>`; got != want {
		t.Errorf("placeholders: got %s, want %s", got, want)
	}
	if got, want := PasswordSignInCommand("Acme Corp", "ana@acme.example"),
		`dbgorilla login --organization 'Acme Corp' --account 'ana@acme.example'`; got != want {
		t.Errorf("values: got %s, want %s", got, want)
	}
}

// The command is printed for the user to paste into a shell. Pasting it must
// pass each value through as one literal argument and run nothing else,
// whatever the organization or account contains. The test pastes it into a
// real POSIX shell, with a stand-in dbgorilla that records its arguments.
func TestPasswordSignInCommand_PastesSafely(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell here")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	fake := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\0' \"$a\"; done > \"" + argsFile + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, "dbgorilla"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(dir, "ran")
	cases := map[string]string{
		"command substitution": "A$(touch " + ran + ")",
		"backticks":            "A`touch " + ran + "`",
		"variable":             "Pa$$ $HOME Corp",
		"history bang":         "Hi! there",
		"single quote":         "Ann's Org",
		"double quote":         `The "Best" Org`,
		"backslash":            `back\slash\n`,
		"spaces":               "  two  spaces  ",
		"leading dash":         "-x",
		"semicolon":            "a; touch " + ran,
		"newline":              "line one\ntouch " + ran,
		"glob":                 "*",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			_ = os.Remove(argsFile)
			line := PasswordSignInCommand(value, value)
			cmd := exec.Command(sh, "-c", line)
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("pasting %q failed: %v\n%s", line, err, out)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Fatalf("pasting %q ran a command", line)
			}
			raw, err := os.ReadFile(argsFile)
			if err != nil {
				t.Fatalf("stand-in dbgorilla never ran for %q: %v", line, err)
			}
			got := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
			want := []string{"login", "--organization", value, "--account", value}
			if strings.Join(got, "|") != strings.Join(want, "|") || len(got) != len(want) {
				t.Errorf("pasting %q gave arguments %q, want %q", line, got, want)
			}
		})
	}
}
