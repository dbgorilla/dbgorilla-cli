package collector

import (
	"strings"
	"testing"
)

const loadedID = "sha256:4b825dc642cb6eb9a060e54bf8d69288fbee4904a5b7e6f0b2e0e7c4a1b2c3d4"

func TestLoadImage_RunsByIDAndKeepsTheTagForDisplay(t *testing.T) {
	fakeDocker(t)
	t.Setenv("HP_LOAD_STDIN", "archive-bytes")
	t.Setenv("HP_LOAD_OUT", "Loaded image: "+ImageRepo+":0.3.4")
	t.Setenv("HP_IMAGE_ID_OUT", loadedID)

	id, tag, err := LoadImage(strings.NewReader("archive-bytes"))
	if err != nil {
		t.Fatal(err)
	}
	if id != loadedID {
		t.Errorf("id = %q, want the loaded image's ID", id)
	}
	if tag != ImageRepo+":0.3.4" {
		t.Errorf("tag = %q", tag)
	}
}

func TestLoadImage_UntaggedArchive(t *testing.T) {
	fakeDocker(t)
	t.Setenv("HP_LOAD_OUT", "Loaded image ID: "+loadedID)

	id, tag, err := LoadImage(strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	if id != loadedID || tag != "" {
		t.Errorf("id, tag = %q, %q", id, tag)
	}
}

func TestLoadImage_DockerFailureIsReported(t *testing.T) {
	fakeDocker(t)
	t.Setenv("HP_LOAD_EXIT", "1")
	t.Setenv("HP_LOAD_STDERR", "unexpected EOF")

	_, _, err := LoadImage(strings.NewReader("truncated"))
	if err == nil || !strings.Contains(err.Error(), "unexpected EOF") {
		t.Fatalf("err = %v, want docker's message", err)
	}
}

func TestLoadImage_OutputNamingNoImage(t *testing.T) {
	fakeDocker(t)
	t.Setenv("HP_LOAD_OUT", "something else entirely")

	if _, _, err := LoadImage(strings.NewReader("x")); err == nil {
		t.Fatal("output that names no image must be an error, not an empty ref to run")
	}
}

func TestLoadImage_RejectsAnIDThatIsNotOne(t *testing.T) {
	fakeDocker(t)
	t.Setenv("HP_LOAD_OUT", "Loaded image: "+ImageRepo+":0.3.4")
	t.Setenv("HP_IMAGE_ID_OUT", "")

	if _, _, err := LoadImage(strings.NewReader("x")); err == nil {
		t.Fatal("an empty ID must be an error")
	}
}

func TestPinnedRef_AnImageIDIsAlreadyPinned(t *testing.T) {
	fakeDocker(t)
	// Any pull would fail: the point of a loaded image is a host that cannot.
	t.Setenv("HP_PULL_EXIT", "1")

	got, err := PinnedRef(loadedID)
	if err != nil {
		t.Fatalf("an image ID must not be pulled: %v", err)
	}
	if got != loadedID {
		t.Errorf("PinnedRef = %q, want the ID unchanged", got)
	}
}

func TestServedImagePath_NamesThisArchitecture(t *testing.T) {
	orig := goarch
	goarch = "arm64"
	t.Cleanup(func() { goarch = orig })

	if got := ServedImagePath(); got != "/cli/dbg-collector-linux-arm64.tar.gz" {
		t.Errorf("ServedImagePath = %q", got)
	}
}
