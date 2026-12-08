package cmd

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dbgorilla/dbgorilla-cli/internal/collector"
	"github.com/dbgorilla/dbgorilla-cli/internal/config"
	"github.com/dbgorilla/dbgorilla-cli/internal/httpx"
)

// installCapturing runs a docker install and returns the container it started.
func installCapturing(t *testing.T, flags map[string]string) collector.Runner {
	t.Helper()
	writeTokens(t)
	setInstallStubs(t, nil, cleanReport(), nil)
	var started collector.Runner
	runContainer = func(r collector.Runner) error { started = r; return nil }
	host, port := openDBPort(t)
	srv := installServer(t, "agent-x")
	t.Cleanup(srv.Close)

	c := installTestCmd()
	mustSet(t, c, "api-url", srv.URL)
	for k, v := range map[string]string{"db-user": "ro", "db-host": host, "db-port": port, "db-password": "pw"} {
		mustSet(t, c, k, v)
	}
	for k, v := range flags {
		mustSet(t, c, k, v)
	}
	var err error
	out := capture(t, func() { err = runInstall(c, nil) })
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	return started
}

func writeCAFile(t *testing.T) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "ca.pem")
	block := &pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunInstall_TheCollectorTrustsTheCLIsCA(t *testing.T) {
	isolate(t)
	ca := writeCAFile(t)
	t.Setenv("DBGORILLA_CA_CERT", ca)

	started := installCapturing(t, nil)

	if started.CACertPath != ca {
		t.Errorf("container CA = %q, want the CA the CLI trusts (%s)", started.CACertPath, ca)
	}
}

func TestRunInstall_ExplicitCACertWins(t *testing.T) {
	isolate(t)
	t.Setenv("DBGORILLA_CA_CERT", writeCAFile(t))
	explicit := writeCAFile(t)

	started := installCapturing(t, map[string]string{"ca-cert": explicit})

	if started.CACertPath != explicit {
		t.Errorf("container CA = %q, want --ca-cert (%s)", started.CACertPath, explicit)
	}
}

func TestUseConfiguredCA_AnUnreadableFileIsAnError(t *testing.T) {
	isolate(t)
	t.Setenv("DBGORILLA_CA_CERT", filepath.Join(t.TempDir(), "absent.pem"))

	err := useConfiguredCA(baseCmd())
	if err == nil || !strings.Contains(err.Error(), "dbg config set ca-cert") {
		t.Fatalf("err = %v, want a failure naming the fix", err)
	}
}

func TestConfigSetCACert_StoresAnAbsolutePathToARealCertificate(t *testing.T) {
	isolate(t)
	ca := writeCAFile(t)
	dir, name := filepath.Split(ca)
	t.Chdir(dir)

	capture(t, func() {
		if err := configSetCmd.RunE(configSetCmd, []string{"ca-cert", name}); err != nil {
			t.Fatal(err)
		}
	})
	u, _ := config.LoadUser()
	if u.API.CACert != ca {
		t.Errorf("stored ca_cert = %q, want the absolute path %q", u.API.CACert, ca)
	}
}

func TestConfigSetCACert_RefusesAFileThatIsNotACertificate(t *testing.T) {
	isolate(t)
	path := filepath.Join(t.TempDir(), "key.txt")
	if err := os.WriteFile(path, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := configSetCmd.RunE(configSetCmd, []string{"ca-cert", path}); err == nil {
		t.Fatal("a file with no certificate must be refused at set time, not at the next login")
	}
	if u, _ := config.LoadUser(); u.API.CACert != "" {
		t.Errorf("a refused file must not be stored, got %q", u.API.CACert)
	}
}

func TestStartup_TrustsTheConfiguredCA(t *testing.T) {
	isolate(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DBGORILLA_CA_CERT", path)
	t.Cleanup(httpx.ClearCACert)

	if err := rootCmd.PersistentPreRunE(baseCmd(), nil); err != nil {
		t.Fatal(err)
	}
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: httpx.TLSConfig()}}
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatalf("after startup the configured CA must be trusted: %v", err)
	}
	_ = resp.Body.Close()
}

func useHostBundle(t *testing.T) string {
	t.Helper()
	ca := writeCAFile(t)
	orig := hostCABundles
	hostCABundles = []string{filepath.Join(t.TempDir(), "absent.crt"), ca}
	t.Cleanup(func() { hostCABundles = orig })
	real, err := filepath.EvalSymlinks(ca) // macOS temp dirs sit behind /var -> /private/var
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func TestRunInstall_SelfHostedFallsBackToTheHostBundle(t *testing.T) {
	isolate(t)
	bundle := useHostBundle(t)

	started := installCapturing(t, nil)

	if started.CACertPath != bundle {
		t.Errorf("container CA = %q, want the host bundle (%s)", started.CACertPath, bundle)
	}
}

func TestRunInstall_ConfiguredCABeatsTheHostBundle(t *testing.T) {
	isolate(t)
	useHostBundle(t)
	ca := writeCAFile(t)
	t.Setenv("DBGORILLA_CA_CERT", ca)

	started := installCapturing(t, nil)

	if started.CACertPath != ca {
		t.Errorf("container CA = %q, want the configured CA (%s)", started.CACertPath, ca)
	}
}

func TestRequestedCACert_TheDefaultDeploymentKeepsBuiltInRoots(t *testing.T) {
	isolate(t)
	useHostBundle(t)

	if got := requestedCACert(baseCmd()); got != "" {
		t.Errorf("CA for %s = %q, want none", config.DefaultAPIURL, got)
	}
}

func TestRequestedCACert_NoHostBundleMeansNoMount(t *testing.T) {
	isolate(t)
	orig := hostCABundles
	hostCABundles = []string{filepath.Join(t.TempDir(), "absent.crt")}
	t.Cleanup(func() { hostCABundles = orig })
	t.Setenv("DBGORILLA_API_URL", "https://dbg.example.com")

	if got := requestedCACert(baseCmd()); got != "" {
		t.Errorf("CA = %q, want none", got)
	}
}

func TestConfigSetImageSource_RefusesAnUnknownValue(t *testing.T) {
	isolate(t)
	if err := configSetCmd.RunE(configSetCmd, []string{"image-source", "airgapped"}); err == nil {
		t.Fatal("an unknown image-source must be refused")
	}
	capture(t, func() {
		if err := configSetCmd.RunE(configSetCmd, []string{"image-source", "deployment"}); err != nil {
			t.Fatal(err)
		}
	})
	if u, _ := config.LoadUser(); u.API.ImageSource != config.ImageSourceDeployment {
		t.Errorf("stored image_source = %q", u.API.ImageSource)
	}
}
