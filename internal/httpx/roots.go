package httpx

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"sync"
)

var (
	rootsMu sync.RWMutex
	roots   *x509.CertPool
)

// UseCACert makes every client in this CLI trust the certificates in the PEM
// file at path, in addition to the system's. It is for a deployment whose
// certificate comes from a private authority the machine does not trust.
//
// Call it before the first request: the API client's transport is built once
// and keeps the pool it was built with.
func UseCACert(path string) error {
	pool, err := LoadCACert(path)
	if err != nil {
		return err
	}
	rootsMu.Lock()
	roots = pool
	rootsMu.Unlock()
	return nil
}

// LoadCACert returns the system roots plus the certificates in the PEM file at
// path, refusing a file that holds none.
func LoadCACert(path string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading CA certificate: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("CA certificate " + path + " holds no PEM certificate")
	}
	return pool, nil
}

// TLSConfig returns the verifying TLS configuration every client uses: the
// system roots, plus the CA from UseCACert when one was given.
func TLSConfig() *tls.Config {
	rootsMu.RLock()
	defer rootsMu.RUnlock()
	return &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
}

// ClearCACert returns every client built afterwards to the system roots alone.
func ClearCACert() {
	rootsMu.Lock()
	roots = nil
	rootsMu.Unlock()
}
