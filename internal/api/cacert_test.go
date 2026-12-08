package api

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/dbgorilla/dbgorilla-cli/internal/httpx"
)

func TestClient_TrustsTheConfiguredCA(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := httpx.UseCACert(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(httpx.ClearCACert)
	// The secure transport is built once per process; build it after the CA.
	transportOnce, transportSecure = sync.Once{}, nil
	t.Cleanup(func() { transportOnce, transportSecure = sync.Once{}, nil })

	if _, _, err := NewClient(srv.URL).Get("/"); err != nil {
		t.Fatalf("a deployment signed by the configured CA must verify: %v", err)
	}
}
