package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dbgorilla/dbgorilla-cli/internal/api"
	"github.com/dbgorilla/dbgorilla-cli/internal/collector"
	"github.com/dbgorilla/dbgorilla-cli/internal/config"
)

const servedID = "sha256:0d3c1b2a4f5e6d7c8b9a0f1e2d3c4b5a6f7e8d9c0b1a2f3e4d5c6b7a8f9e0d1c"

// stubServedImage makes the deployment serve (or not) a collector image, and
// reports whether anything asked for it.
func stubServedImage(t *testing.T, id, tag string, err error) *bool {
	t.Helper()
	asked := false
	orig := serveImage
	serveImage = func(context.Context, *api.Client) (string, string, error) {
		asked = true
		return id, tag, err
	}
	t.Cleanup(func() { serveImage = orig })
	return &asked
}

func TestResolveDockerImage_TheDeploymentsImageWins(t *testing.T) {
	stubServedImage(t, servedID, collector.ImageRepo+":0.3.4", nil)
	// A host that loads the served image may have no route to the registry.
	stubLatestRelease(t, "", errors.New("registry must not be asked"))

	var img, source string
	var err error
	capture(t, func() {
		img, source, err = resolveDockerImage(imageTestCmd(), api.NewClient("https://dbg.example.com"))
	})
	if err != nil {
		t.Fatal(err)
	}
	if img != servedID {
		t.Errorf("image = %q, want the loaded image's ID", img)
	}
	if !strings.Contains(source, "0.3.4") || !strings.Contains(source, "served by this deployment") {
		t.Errorf("source = %q, want the version and where it came from", source)
	}
}

func TestResolveDockerImage_NotServedFallsBackToTheNewestRelease(t *testing.T) {
	stubServedImage(t, "", "", api.ErrNotServed)
	stubLatestRelease(t, "0.12.1", nil)

	var img string
	var err error
	capture(t, func() { img, _, err = resolveDockerImage(imageTestCmd(), api.NewClient("https://dbg.example.com")) })
	if err != nil {
		t.Fatal(err)
	}
	if img != collector.ImageRepo+":0.12.1" {
		t.Errorf("image = %q, want the newest release", img)
	}
}

func TestResolveDockerImage_AServerErrorFallsBackToTheNewestRelease(t *testing.T) {
	stubServedImage(t, "", "", fmt.Errorf("GET /cli/x: HTTP 502: %w", api.ErrUnavailable))
	stubLatestRelease(t, "0.12.1", nil)

	var img string
	var err error
	out := capture(t, func() { img, _, err = resolveDockerImage(imageTestCmd(), api.NewClient("https://dbg.example.com")) })
	if err != nil {
		t.Fatal(err)
	}
	if img != collector.ImageRepo+":0.12.1" {
		t.Errorf("image = %q, want the newest release", img)
	}
	if !strings.Contains(out, "HTTP 502") {
		t.Errorf("output should say why it used the registry:\n%s", out)
	}
}

func TestResolveDockerImage_DeploymentSourceNeverUsesTheRegistry(t *testing.T) {
	isolate(t)
	for _, served := range []error{api.ErrNotServed, fmt.Errorf("HTTP 502: %w", api.ErrUnavailable)} {
		stubServedImage(t, "", "", served)
		stubLatestRelease(t, "0.12.1", nil)
		c := imageTestCmd()
		mustSet(t, c, "image-source", "deployment")

		_, _, err := resolveDockerImage(c, api.NewClient("https://dbg.example.com"))
		if err == nil || !strings.Contains(err.Error(), "--image-source registry") {
			t.Errorf("served=%v: err = %v, want a refusal naming the way out", served, err)
		}
	}
}

func TestResolveDockerImage_RegistrySourceSkipsTheDeployment(t *testing.T) {
	isolate(t)
	asked := stubServedImage(t, servedID, "", nil)
	stubLatestRelease(t, "0.12.1", nil)
	c := imageTestCmd()
	mustSet(t, c, "image-source", "registry")

	img, _, err := resolveDockerImage(c, api.NewClient("https://dbg.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if *asked || img != collector.ImageRepo+":0.12.1" {
		t.Errorf("asked deployment = %v, image = %q; want the newest release only", *asked, img)
	}
}

func TestResolveDockerImage_SavedSourceAppliesOnlyToItsDeployment(t *testing.T) {
	isolate(t)
	cfg, _ := config.LoadUser()
	cfg.API.URL = "https://dbg.example.com"
	cfg.API.ImageSource = config.ImageSourceDeployment
	if err := cfg.SaveUser(); err != nil {
		t.Fatal(err)
	}
	stubServedImage(t, "", "", api.ErrNotServed)
	stubLatestRelease(t, "0.12.1", nil)

	own := imageTestCmd()
	mustSet(t, own, "api-url", "https://dbg.example.com")
	if _, _, err := resolveDockerImage(own, api.NewClient("https://dbg.example.com")); err == nil {
		t.Error("the saved deployment source must stop a registry fallback for its own deployment")
	}

	other := imageTestCmd()
	mustSet(t, other, "api-url", config.DefaultAPIURL)
	var img string
	var err error
	capture(t, func() { img, _, err = resolveDockerImage(other, api.NewClient(config.DefaultAPIURL)) })
	if err != nil || img != collector.ImageRepo+":0.12.1" {
		t.Errorf("another deployment: image = %q, err = %v; want the newest release", img, err)
	}
}

func TestResolveImage_DeploymentSourceIsRefusedOffDocker(t *testing.T) {
	isolate(t)
	stubLatestRelease(t, "0.12.1", nil)
	c := imageTestCmd()
	mustSet(t, c, "image-source", "deployment")

	if _, _, err := resolveImage(c); err == nil || !strings.Contains(err.Error(), "Docker") {
		t.Errorf("err = %v, want a refusal for a registry-only target", err)
	}
}

func TestResolveDockerImage_ExplicitImageSkipsTheDeployment(t *testing.T) {
	asked := stubServedImage(t, servedID, "", nil)
	c := imageTestCmd()
	mustSet(t, c, "image", "registry.example.com/dbg-collector:0.3.4")

	img, _, err := resolveDockerImage(c, api.NewClient("https://dbg.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if *asked {
		t.Error("an explicit --image must not download the deployment's image")
	}
	if img != "registry.example.com/dbg-collector:0.3.4" {
		t.Errorf("image = %q", img)
	}
}

func TestResolveDockerImage_AFailedLoadDoesNotFallBack(t *testing.T) {
	stubServedImage(t, "", "", errors.New("docker load failed: unexpected EOF"))
	stubLatestRelease(t, "0.12.1", nil)

	var err error
	capture(t, func() { _, _, err = resolveDockerImage(imageTestCmd(), api.NewClient("https://dbg.example.com")) })
	if err == nil {
		t.Fatal("a served image that fails to load must be an error, not a silent switch to the registry")
	}
	if !strings.Contains(err.Error(), "unexpected EOF") || !strings.Contains(err.Error(), "--image") {
		t.Errorf("err = %v, want the cause and the way out", err)
	}
}

// installWithServedImage runs a docker install against a deployment that
// serves its own collector image, returning the container it started.
func installWithServedImage(t *testing.T) (collector.Runner, string) {
	t.Helper()
	writeTokens(t)
	setInstallStubs(t, nil, cleanReport(), nil)
	pinImage = collector.PinnedRef // the real one: an image ID must not be pulled
	stubServedImage(t, servedID, collector.ImageRepo+":0.3.4", nil)
	stubLatestRelease(t, "", errors.New("registry must not be asked"))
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
	var err error
	out := capture(t, func() { err = runInstall(c, nil) })
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	return started, out
}

func TestRunInstall_RunsTheServedImageByID(t *testing.T) {
	isolate(t)
	started, out := installWithServedImage(t)

	if started.Image != servedID {
		t.Errorf("container image = %q, want the loaded ID", started.Image)
	}
	// Recorded as run, so status and upgrade see what is actually running.
	if st, _ := collector.LoadState(); st == nil || st.Image != servedID {
		t.Errorf("state = %+v, want the loaded ID recorded", st)
	}
	if !strings.Contains(out, "served by this deployment") {
		t.Errorf("output does not say where the image came from:\n%s", out)
	}
}

func TestRunCollectorUpgrade_LocalLoadsTheServedImage(t *testing.T) {
	isolate(t)
	origPin := pinImage
	pinImage = collector.PinnedRef
	t.Cleanup(func() { pinImage = origPin })
	stubServedImage(t, servedID, collector.ImageRepo+":0.3.5", nil)
	stubLatestRelease(t, "", errors.New("registry must not be asked"))
	var started collector.Runner
	orig := runContainer
	runContainer = func(r collector.Runner) error { started = r; return nil }
	t.Cleanup(func() { runContainer = orig })

	if err := collector.SaveState(&collector.State{
		AgentID: "agent-local", Target: "docker", ContainerName: "dbg-collector",
		Image: "sha256:1111111111111111111111111111111111111111111111111111111111111111",
	}); err != nil {
		t.Fatal(err)
	}

	var err error
	out := capture(t, func() { err = runCollectorUpgrade(upgradeTestCmd(t), nil) })
	if err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	if started.Image != servedID {
		t.Errorf("container image = %q, want the newly served ID", started.Image)
	}
}
