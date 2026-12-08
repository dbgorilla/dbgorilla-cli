package config

import "testing"

func TestResolveCACert_EnvWins(t *testing.T) {
	home := setup(t)
	writeUserConfig(t, home, "[api]\nurl = \"https://dbg.example.com\"\nca_cert = \"/from/config.pem\"\n")
	t.Setenv("DBGORILLA_CA_CERT", "/from/env.pem")

	if got := ResolveCACert("https://dbg.example.com"); got != "/from/env.pem" {
		t.Errorf("ResolveCACert = %q, want the env value", got)
	}
}

func TestResolveCACert_UserConfigForItsOwnDeployment(t *testing.T) {
	home := setup(t)
	t.Setenv("DBGORILLA_CA_CERT", "")
	writeUserConfig(t, home, "[api]\nurl = \"https://dbg.example.com\"\nca_cert = \"/from/config.pem\"\n")

	if got := ResolveCACert("https://dbg.example.com"); got != "/from/config.pem" {
		t.Errorf("ResolveCACert = %q, want the configured CA", got)
	}
	// An authority trusted for one deployment is not trusted for every host
	// --api-url can name.
	if got := ResolveCACert("https://other.example.com"); got != "" {
		t.Errorf("ResolveCACert for another host = %q, want none", got)
	}
}

func TestResolveCACert_SystemConfig(t *testing.T) {
	setup(t)
	t.Setenv("DBGORILLA_CA_CERT", "")
	useSystemConfig(t, "[api]\nca_cert = \"/etc/dbgorilla/ca.pem\"\n")

	if got := ResolveCACert(""); got != "/etc/dbgorilla/ca.pem" {
		t.Errorf("ResolveCACert = %q, want the system CA", got)
	}
}

func TestResolveCACert_NoneConfigured(t *testing.T) {
	setup(t)
	t.Setenv("DBGORILLA_CA_CERT", "")
	useSystemConfig(t, "")

	if got := ResolveCACert(""); got != "" {
		t.Errorf("ResolveCACert = %q, want none", got)
	}
}
