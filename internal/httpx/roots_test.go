package httpx

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func resetRoots(t *testing.T) {
	t.Helper()
	t.Cleanup(ClearCACert)
}

// serverCAFile writes the test server's self-signed certificate as a PEM file,
// standing in for a deployment's private authority.
func serverCAFile(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	block := &pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func get(url string) error {
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: TLSConfig()}}
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func TestUseCACert_TrustsAServerTheSystemDoesNot(t *testing.T) {
	resetRoots(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()

	if err := get(srv.URL); err == nil {
		t.Fatal("a private authority must not be trusted before UseCACert")
	}
	if err := UseCACert(serverCAFile(t, srv)); err != nil {
		t.Fatal(err)
	}
	if err := get(srv.URL); err != nil {
		t.Fatalf("after UseCACert the server must verify: %v", err)
	}
}

func TestUseCACert_RejectsAFileWithNoCertificate(t *testing.T) {
	resetRoots(t)
	path := filepath.Join(t.TempDir(), "not.pem")
	if err := os.WriteFile(path, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UseCACert(path); err == nil {
		t.Fatal("a file with no PEM certificate must be refused, not silently ignored")
	}
	if TLSConfig().RootCAs != nil {
		t.Error("a refused file must leave the system roots in place")
	}
}

func TestUseCACert_MissingFile(t *testing.T) {
	resetRoots(t)
	if err := UseCACert(filepath.Join(t.TempDir(), "absent.pem")); err == nil {
		t.Fatal("a missing file must be an error")
	}
}

func TestTLSConfig_DefaultsToSystemRoots(t *testing.T) {
	resetRoots(t)
	if TLSConfig().RootCAs != nil {
		t.Error("with no CA configured, RootCAs must be nil so Go uses the system pool")
	}
}
