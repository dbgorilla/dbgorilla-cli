package auth

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/dbgorilla/dbgorilla-cli/internal/httpx"
)

func TestHTTPClient_TrustsTheConfiguredCA(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := httpx.UseCACert(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(httpx.ClearCACert)

	resp, err := httpClient(false).Get(srv.URL)
	if err != nil {
		t.Fatalf("sign-in against a deployment signed by the configured CA must verify: %v", err)
	}
	_ = resp.Body.Close()
}
