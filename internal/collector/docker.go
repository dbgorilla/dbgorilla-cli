package collector

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// Seams for tests. These default to the stdlib implementations so production
// behavior is unchanged; tests substitute fakes to avoid invoking a real
// docker daemon or depending on the host OS.
var (
	execCommand = exec.Command
	// caTrust reports how an image takes a private CA; tests replace it.
	caTrust      = imageCATrust
	execLookPath = exec.LookPath
	goos         = runtime.GOOS
	goarch       = runtime.GOARCH
)

// ImageRepo is the published collector repository. Images are named
// `<ImageRepo>:<version>`.
const ImageRepo = "dbgorillapublic.azurecr.io/dbg-collector"

// DefaultImage is the repository's moving tag. Nothing installs it: with no
// --image, an install resolves the newest release with LatestRelease and
// deploys that exact version, so a restart cannot move the collector.
const DefaultImage = ImageRepo + ":latest"

// ImageForVersion returns the image ref for a version string.
func ImageForVersion(version string) string {
	return ImageRepo + ":" + version
}

// PinnedRef ensures ref is pinned to an immutable digest before we run it.
// If ref already carries an @sha256 digest it is returned unchanged. Otherwise
// — a resolved release like "<repo>:0.2.0" or a bare --image tag — the image is
// pulled and its repo digest resolved, yielding "<ref>@sha256:...". A tag is
// mutable; a digest is not.
func PinnedRef(ref string) (string, error) {
	// A bare image ID (from LoadImage) is as fixed as a digest.
	if strings.Contains(ref, "@sha256:") || strings.HasPrefix(ref, "sha256:") {
		return ref, nil
	}
	if err := docker("pull", ref); err != nil {
		return "", err
	}
	out, err := execCommand("docker", "inspect", "-f", "{{index .RepoDigests 0}}", ref).Output()
	if err != nil {
		return "", fmt.Errorf("cannot resolve image digest for %s (is it pushed to a registry?): %w", ref, err)
	}
	return pinnedRefFrom(ref, strings.TrimSpace(string(out)))
}

// pinnedRefFrom combines a human-readable ref (repo:tag) with the digest from a
// "repo@sha256:..." RepoDigests entry, yielding "repo:tag@sha256:...". Split
// out from PinnedRef so the string logic is unit-testable without a docker
// daemon.
func pinnedRefFrom(ref, repoDigest string) (string, error) {
	_, digest, found := strings.Cut(repoDigest, "@")
	if !found || !strings.HasPrefix(digest, "sha256:") {
		return "", fmt.Errorf("unexpected repo digest %q for %s", repoDigest, ref)
	}
	return ref + "@" + digest, nil
}

// ServedImagePath is where a deployment serves a collector image for this
// machine's architecture, for a host that cannot reach the public registry.
// The file is `docker save` output, optionally compressed.
func ServedImagePath() string {
	return "/cli/dbg-collector-linux-" + goarch + ".tar.gz"
}

// LoadImage feeds an image archive to `docker load` and returns the loaded
// image's ID ("sha256:...") and its tag ("" when untagged). Run the ID: a
// loaded tag has no registry digest, and pinning one would mean a pull.
func LoadImage(archive io.Reader) (id, tag string, err error) {
	c := execCommand("docker", "load")
	c.Stdin = archive
	out, err := c.CombinedOutput()
	if err != nil {
		return "", "", fmt.Errorf("docker load failed: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	ref, tag := loadedRef(string(out))
	if ref == "" {
		return "", "", fmt.Errorf("docker load named no image:\n%s", strings.TrimSpace(string(out)))
	}
	if strings.HasPrefix(ref, "sha256:") {
		return ref, "", nil
	}
	idOut, err := execCommand("docker", "image", "inspect", "-f", "{{.Id}}", ref).Output()
	if err != nil {
		return "", "", fmt.Errorf("cannot read the ID of loaded image %s: %w", ref, err)
	}
	id = strings.TrimSpace(string(idOut))
	if !strings.HasPrefix(id, "sha256:") {
		return "", "", fmt.Errorf("unexpected image ID %q for %s", id, ref)
	}
	return id, tag, nil
}

// loadedRef reads `docker load` output ("Loaded image: <tag>" or
// "Loaded image ID: sha256:...") and returns what to inspect and the tag, if
// any. The collector archive holds one image, so the first line wins.
func loadedRef(out string) (ref, tag string) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "Loaded image ID: "); ok {
			return strings.TrimSpace(v), ""
		}
		if v, ok := strings.CutPrefix(line, "Loaded image: "); ok {
			v = strings.TrimSpace(v)
			return v, v
		}
	}
	return "", ""
}

// DefaultContainerName is the stable name for the local collector container.
const DefaultContainerName = "dbg-collector"

// DockerAvailable returns nil when a usable Docker engine is reachable.
func DockerAvailable() error {
	if _, err := execLookPath("docker"); err != nil {
		return fmt.Errorf("docker not found on PATH. Install Docker Desktop or Colima, then retry")
	}
	if out, err := execCommand("docker", "info").CombinedOutput(); err != nil {
		return fmt.Errorf("docker is installed but the engine is not responding (is it running?):\n%s",
			strings.TrimSpace(string(out)))
	}
	return nil
}

// Runner drives the collector container's lifecycle via the docker CLI.
type Runner struct {
	Name        string
	Image       string
	ConfigPath  string
	EnvFilePath string
	// CACertPath, when set, is a PEM CA bundle mounted into the container. An
	// image that reads dbgorilla.ca_cert gets it there, added to its system
	// roots; any other image gets SSL_CERT_FILE, which replaces them (see
	// imageCATrust).
	CACertPath string
}

// containerCAPath is where the user's CA bundle is mounted inside the container.
const containerCAPath = "/etc/ssl/certs/dbg-collector-ca.pem"

// collectorCAEnv is the collector setting (dbgorilla.ca_cert) that adds a CA to
// its system roots.
const collectorCAEnv = "DBG__DBGORILLA__CA_CERT"

// caCertEnvLabel is the image label naming the env var that carries
// dbgorilla.ca_cert. Images built before that setting have no such label.
const caCertEnvLabel = "com.dbgorilla.collector.ca-cert-env"

// CATrust is how a collector image takes a private CA.
type CATrust int

const (
	// CATrustUnknown: the image's labels could not be read.
	CATrustUnknown CATrust = iota
	// CATrustReplaces: an image without dbgorilla.ca_cert; only SSL_CERT_FILE,
	// which replaces the system roots.
	CATrustReplaces
	// CATrustAdds: the image reads dbgorilla.ca_cert, added to the system roots.
	CATrustAdds
)

// imageCATrust reads the image's label. A version tag would not do: a release
// retags an image built earlier, and --image or a served image may have no tag.
// It needs the image locally, which holds once it has been pulled or loaded.
func imageCATrust(image string) CATrust {
	out, err := execCommand("docker", "image", "inspect", "-f",
		`{{index .Config.Labels "`+caCertEnvLabel+`"}}`, image).Output()
	if err != nil {
		return CATrustUnknown
	}
	if strings.TrimSpace(string(out)) == collectorCAEnv {
		return CATrustAdds
	}
	return CATrustReplaces
}

// caNote is the one line printed when the image cannot add a CA to its system
// roots, so it falls back to SSL_CERT_FILE; empty when nothing needs saying.
func caNote(trust CATrust) string {
	switch trust {
	case CATrustReplaces:
		return "This collector image trusts only the CA file you gave, not public certificates as well; a newer collector image trusts both."
	case CATrustUnknown:
		return "Could not read the collector image's labels, so it gets the CA file as SSL_CERT_FILE: it will trust only that CA, not public certificates as well."
	}
	return ""
}

// runArgs builds the `docker run` argument list. On Linux we add the
// host-gateway mapping so host.docker.internal resolves (it is native on
// Docker Desktop). Secrets arrive via --env-file, never on argv.
func (r Runner) runArgs() []string {
	args := []string{"run", "-d", "--name", r.Name, "--restart", "unless-stopped"}
	if goos == "linux" {
		args = append(args, "--add-host="+DockerHostInternal+":host-gateway")
	}
	args = append(args,
		"--env-file", r.EnvFilePath,
		"-v", r.ConfigPath+":/etc/dbg-collector/collector.toml:ro",
	)
	if r.CACertPath != "" {
		env := "SSL_CERT_FILE"
		if caTrust(r.Image) == CATrustAdds {
			env = collectorCAEnv
		}
		args = append(args,
			"-v", r.CACertPath+":"+containerCAPath+":ro",
			"-e", env+"="+containerCAPath,
		)
	}
	args = append(args,
		r.Image,
		"--config-file", "/etc/dbg-collector/collector.toml",
	)
	return args
}

// Run starts the collector container detached.
func (r Runner) Run() error {
	if note := r.CANote(); note != "" {
		fmt.Println(note)
	}
	return docker(r.runArgs()...)
}

// CANote is the one line to show when the image cannot add the CA to its
// system roots; empty when no CA is given or the image can.
func (r Runner) CANote() string {
	if r.CACertPath == "" {
		return ""
	}
	return caNote(caTrust(r.Image))
}

// RunCommandString returns the printable `docker run ...` invocation, for
// dry-run output. Secrets are not on argv (they ride --env-file), so this is
// safe to display.
func (r Runner) RunCommandString() string {
	return "docker " + strings.Join(r.runArgs(), " ")
}

// Start (re)starts an existing stopped container.
func (r Runner) Start() error { return docker("start", r.Name) }

// Stop stops the running container.
func (r Runner) Stop() error { return docker("stop", r.Name) }

// Restart restarts the container.
func (r Runner) Restart() error { return docker("restart", r.Name) }

// Remove force-removes the container (stopping it first if needed).
func (r Runner) Remove() error { return docker("rm", "-f", r.Name) }

// Logs streams container logs to stdout/stderr. When follow is true it blocks
// until interrupted.
func (r Runner) Logs(follow bool, tail string) error {
	args := []string{"logs"}
	if follow {
		args = append(args, "-f")
	}
	if tail != "" {
		args = append(args, "--tail", tail)
	}
	args = append(args, r.Name)
	cmd := execCommand("docker", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// Running reports whether the container exists and is currently running.
func (r Runner) Running() (exists bool, running bool, err error) {
	out, err := execCommand("docker", "inspect", "-f", "{{.State.Running}}", r.Name).CombinedOutput()
	if err != nil {
		// inspect exits non-zero when the container does not exist.
		if strings.Contains(string(out), "No such object") {
			return false, false, nil
		}
		return false, false, nil
	}
	return true, strings.TrimSpace(string(out)) == "true", nil
}

// Health reports the container's docker state and how many times it has
// restarted. A container that is restart-looping (crash on boot, e.g. an
// unreadable config mount) reports State "restarting" with a climbing
// RestartCount, which from the outside looks nothing like a healthy start.
func (r Runner) Health() (state string, restarts int, err error) {
	out, err := execCommand("docker", "inspect", "-f", "{{.State.Status}} {{.RestartCount}}", r.Name).CombinedOutput()
	if err != nil {
		return "", 0, fmt.Errorf("cannot inspect container %s: %w", r.Name, err)
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) != 2 {
		return "", 0, fmt.Errorf("unexpected docker inspect output for %s: %q", r.Name, strings.TrimSpace(string(out)))
	}
	n, convErr := strconv.Atoi(fields[1])
	if convErr != nil {
		return fields[0], 0, nil
	}
	return fields[0], n, nil
}

// RecentLogs returns the last n lines of the container's logs as a string, for
// embedding in a diagnostic message. Runner.Logs streams to stdout instead.
func (r Runner) RecentLogs(n int) string {
	out, err := execCommand("docker", "logs", "--tail", strconv.Itoa(n), r.Name).CombinedOutput()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ImageRef returns the image the container was created from (for status).
func (r Runner) ImageRef() string {
	out, err := execCommand("docker", "inspect", "-f", "{{.Config.Image}}", r.Name).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// docker runs a docker subcommand, returning a wrapped error with output on
// failure.
func docker(args ...string) error {
	out, err := execCommand("docker", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker %s failed: %w\n%s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}
