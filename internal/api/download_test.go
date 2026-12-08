package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func downloadServer(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL)
}

func TestOpenDownload_StreamsTheFile(t *testing.T) {
	c := downloadServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, "image-archive")
	})

	body, err := c.OpenDownload(context.Background(), "/cli/file")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	got, _ := io.ReadAll(body)
	if string(got) != "image-archive" {
		t.Errorf("body = %q", got)
	}
}

func TestOpenDownload_NotFoundIsNotServed(t *testing.T) {
	c := downloadServer(t, func(w http.ResponseWriter, _ *http.Request) {
		http.NotFound(w, nil)
	})
	if _, err := c.OpenDownload(context.Background(), "/cli/file"); !errors.Is(err, ErrNotServed) {
		t.Fatalf("err = %v, want ErrNotServed", err)
	}
}

func TestOpenDownload_AWebPageIsNotServed(t *testing.T) {
	// A single-page app's catch-all answers any path with its index and a 200.
	c := downloadServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<!doctype html>")
	})
	if _, err := c.OpenDownload(context.Background(), "/cli/file"); !errors.Is(err, ErrNotServed) {
		t.Fatalf("err = %v, want ErrNotServed", err)
	}
}

func TestOpenDownload_ServerErrorIsUnavailable(t *testing.T) {
	c := downloadServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	_, err := c.OpenDownload(context.Background(), "/cli/file")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestOpenDownload_ForbiddenIsAnError(t *testing.T) {
	c := downloadServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	_, err := c.OpenDownload(context.Background(), "/cli/file")
	if err == nil || errors.Is(err, ErrNotServed) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want a plain error", err)
	}
}
