// Package config persists non-secret CLI configuration and resolves the API
// URL via a deterministic layered priority chain.
//
// Resolution order for the API URL (highest priority first):
//
//  1. --api-url flag
//  2. DBGORILLA_API_URL env var
//  3. $XDG_CONFIG_HOME/dbgorilla/cli.toml (per-user; defaults to
//     ~/.config/dbgorilla/cli.toml when XDG_CONFIG_HOME is unset)
//  4. /etc/dbgorilla/cli.toml        (system-wide; macOS uses
//     /Library/Application Support/dbgorilla/cli.toml)
//  5. DefaultAPIURL (the hosted production deployment)
//
// The user-config location follows the XDG Base Directory spec rather than a
// proprietary dotfile dir. Dotfile-walking credential stealers find both
// anyway, and XDG alignment lets backup/sync tooling treat dbg like every
// other modern CLI.
//
// The baked-in default targets the hosted product, where the vast majority
// of installs (notably Homebrew, which cannot template a per-deployment URL)
// point. Self-hosted deployments are unaffected in practice: their install
// script (scripts/install.sh.tmpl) writes the user-level config file at
// install time, which outranks the default.
package config

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	configSubdir = "dbgorilla"
	configFile   = "cli.toml"

	// DefaultAPIURL is the hosted production deployment, used when no flag,
	// env var, or config file provides a URL. Any configured layer outranks it.
	DefaultAPIURL = "https://app.dbgorilla.com"
)

// goos indirects runtime.GOOS so the OS-specific path resolution branches can
// be exercised from a single host in tests. Production always reads the real
// runtime.GOOS; tests override this and restore it.
var goos = runtime.GOOS

// systemConfigPathFn indirects SystemConfigPath so LoadSystem can be pointed at
// a temp file in hermetic tests (the real system path is root-owned and not
// writable from a test). Production uses the real SystemConfigPath.
var systemConfigPathFn = SystemConfigPath

// Config is the persisted CLI configuration.
type Config struct {
	API APIConfig `toml:"api"`
}

type APIConfig struct {
	URL string `toml:"url,omitempty"`
	// Insecure mirrors the --insecure flag. Persisted on login when the
	// flag was used so the user doesn't have to pass it on every call
	// against an on-prem deployment with a private CA.
	Insecure bool `toml:"insecure,omitempty"`
	// CACert is a PEM file of extra certificate authorities to trust for this
	// deployment, for one whose certificate the machine does not already
	// trust. Unlike Insecure it keeps verification on.
	CACert string `toml:"ca_cert,omitempty"`
	// ImageSource is where a Docker collector's image comes from: one of
	// ImageSources. Like CACert it applies only to the deployment saved with it.
	ImageSource string `toml:"image_source,omitempty"`
}

// Dir returns the per-user config directory (XDG-aware), creating it if
// needed. On Unix-like systems this is $XDG_CONFIG_HOME/dbgorilla, defaulting
// to ~/.config/dbgorilla. On Windows it's whatever os.UserConfigDir returns
// (typically %AppData%\dbgorilla).
func Dir() (string, error) {
	base, err := userConfigBase()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, configSubdir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("cannot create config directory: %w", err)
	}
	return dir, nil
}

// userConfigBase returns the base XDG-style config directory. We don't use
// os.UserConfigDir on macOS because it returns ~/Library/Application Support
// -- we want cross-platform consistency with ~/.config on macOS too, since
// dbg is a developer-facing CLI and devs expect XDG semantics regardless
// of OS.
func userConfigBase() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return xdg, nil
	}
	if goos == "windows" {
		return os.UserConfigDir()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".config"), nil
}

// UserConfigPath returns the per-user config file path.
func UserConfigPath() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, configFile), nil
}

// SystemConfigPath returns the OS-appropriate system-wide config path used by
// MDM-deployed configurations. This file is read-only from the CLI's point of
// view; we never write it.
func SystemConfigPath() string {
	switch goos {
	case "darwin":
		return "/Library/Application Support/dbgorilla/cli.toml"
	case "windows":
		return `C:\ProgramData\dbgorilla\cli.toml`
	default:
		return "/etc/dbgorilla/cli.toml"
	}
}

// LoadUser reads the per-user config. A missing file returns a zero-value
// Config and nil error.
func LoadUser() (*Config, error) {
	path, err := UserConfigPath()
	if err != nil {
		return &Config{}, err
	}
	return loadFile(path)
}

// LoadSystem reads the system-wide config. A missing file returns a zero-value
// Config and nil error -- system config is optional.
func LoadSystem() (*Config, error) {
	return loadFile(systemConfigPathFn())
}

func loadFile(path string) (*Config, error) {
	cfg := &Config{}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("cannot read config %s: %w", path, err)
	}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return cfg, fmt.Errorf("cannot parse config %s: %w", path, err)
	}
	return cfg, nil
}

// SaveUser writes the per-user config atomically. The write goes to a
// tempfile + rename, with the tempfile created via OpenFile so the mode
// (0600) is enforced even if the destination already exists with weaker
// permissions (which os.WriteFile would otherwise preserve).
func (c *Config) SaveUser() error {
	path, err := UserConfigPath()
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(c); err != nil {
		return fmt.Errorf("cannot serialize config: %w", err)
	}
	data := buf.Bytes()
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("cannot open config tempfile: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("cannot write config: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// ResolvedSource describes where the resolved API URL came from. Useful for
// `dbg config get api-url` so users can see exactly which layer won.
type ResolvedSource string

const (
	SourceFlag    ResolvedSource = "flag"
	SourceEnv     ResolvedSource = "env"
	SourceUser    ResolvedSource = "user-config"
	SourceSystem  ResolvedSource = "system-config"
	SourceDefault ResolvedSource = "default"
)

// ResolveAPIURL returns the API URL using the documented layered priority.
// Returns the URL plus the source it came from. Never returns an empty URL:
// when nothing is configured it falls back to DefaultAPIURL / SourceDefault.
func ResolveAPIURL(flagValue string) (string, ResolvedSource) {
	if flagValue != "" {
		return flagValue, SourceFlag
	}
	if env := os.Getenv("DBGORILLA_API_URL"); env != "" {
		return env, SourceEnv
	}
	if u, _ := LoadUser(); u != nil && u.API.URL != "" {
		return u.API.URL, SourceUser
	}
	if s, _ := LoadSystem(); s != nil && s.API.URL != "" {
		return s.API.URL, SourceSystem
	}
	return DefaultAPIURL, SourceDefault
}

// ResolveInsecure returns whether TLS verification should be skipped for a
// request to apiURL.
//
// If the --insecure flag was explicitly set on the command line, that wins
// (including --insecure=false to deliberately override a persisted true).
// Otherwise a persisted api.insecure applies, but only to the deployment it
// was persisted with: a user who accepted a self-signed certificate for one
// host did not accept one for every host --api-url can name. An empty
// apiURL, or a config with no URL, cannot be compared and keeps the old
// behaviour. flagSet should come from cmd.Flags().Changed("insecure").
func ResolveInsecure(apiURL string, flagValue, flagSet bool) bool {
	if flagSet {
		return flagValue
	}
	if u, _ := LoadUser(); u != nil && u.API.Insecure && sameHostOrUnknown(apiURL, u.API.URL) {
		return true
	}
	if s, _ := LoadSystem(); s != nil && s.API.Insecure && sameHostOrUnknown(apiURL, s.API.URL) {
		return true
	}
	return false
}

// ResolveCACert returns the CA file to trust for requests to apiURL, or "".
// DBGORILLA_CA_CERT wins; otherwise a persisted api.ca_cert applies only to the
// deployment it was persisted with, as api.insecure does.
func ResolveCACert(apiURL string) string {
	if env := os.Getenv("DBGORILLA_CA_CERT"); env != "" {
		return env
	}
	if u, _ := LoadUser(); u != nil && u.API.CACert != "" && sameHostOrUnknown(apiURL, u.API.URL) {
		return u.API.CACert
	}
	if s, _ := LoadSystem(); s != nil && s.API.CACert != "" && sameHostOrUnknown(apiURL, s.API.URL) {
		return s.API.CACert
	}
	return ""
}

// Image sources. Auto uses the image the deployment serves, else the registry.
const (
	ImageSourceAuto       = "auto"
	ImageSourceDeployment = "deployment"
	ImageSourceRegistry   = "registry"
)

// ImageSources lists the valid image-source values.
var ImageSources = []string{ImageSourceAuto, ImageSourceDeployment, ImageSourceRegistry}

// ResolveImageSource returns the saved image source for apiURL, or "".
func ResolveImageSource(apiURL string) string {
	if u, _ := LoadUser(); u != nil && u.API.ImageSource != "" && sameHostOrUnknown(apiURL, u.API.URL) {
		return u.API.ImageSource
	}
	if s, _ := LoadSystem(); s != nil && s.API.ImageSource != "" && sameHostOrUnknown(apiURL, s.API.URL) {
		return s.API.ImageSource
	}
	return ""
}

func sameHostOrUnknown(apiURL, configuredURL string) bool {
	if apiURL == "" || configuredURL == "" {
		return true
	}
	return hostOf(apiURL) == hostOf(configuredURL)
}

func hostOf(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return strings.ToLower(strings.TrimSpace(rawURL))
	}
	return strings.ToLower(u.Host)
}
