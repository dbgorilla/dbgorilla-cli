package ide

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dbgorilla/dbgorilla-cli/internal/auth"
)

// TestSkillBodyIsUsable guards the two things a broken skill fails silently
// on: the agent reads the front matter to decide when to load it, so a skill
// without a name or description is inert, and a skill nobody reads is worse
// than none at all if it is long enough to be skipped.
func TestSkillBodyIsUsable(t *testing.T) {
	if !strings.HasPrefix(skillBody, "---\n") {
		t.Fatal("skill must open with YAML front matter")
	}
	end := strings.Index(skillBody[4:], "\n---\n")
	if end < 0 {
		t.Fatal("skill front matter is never closed")
	}
	front := skillBody[4 : 4+end]
	for _, key := range []string{"name: " + SkillName, "description:"} {
		if !strings.Contains(front, key) {
			t.Errorf("front matter is missing %q:\n%s", key, front)
		}
	}
	// The value of this skill is that it is short enough to always be worth
	// loading. If it grows into documentation, split it or cut it. 50 lines
	// leaves room for the hosted-database steps an agent gets wrong without
	// them (monitoring, login expiry, confirm_name) and no more.
	if n := strings.Count(skillBody, "\n"); n > 50 {
		t.Errorf("skill is %d lines; keep it under 50", n)
	}
}

// TestSkillDir pins where each client reads skills from. A wrong directory
// installs a skill the agent never loads, which is a silent failure: the
// MCP tools work, the agent just never thinks to use them.
func TestSkillDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cases := []struct {
		host    SkillHost
		user    string // relative to home
		project string // relative to the working directory
	}{
		{&ClaudeCode{}, ".claude/skills", ".claude/skills"},
		{&Cursor{}, ".cursor/skills", ".cursor/skills"},
		{&VSCode{}, ".copilot/skills", ".github/skills"},
		{&Opencode{}, ".config/opencode/skills", ".opencode/skills"},
		{&Gemini{}, ".gemini/skills", ".gemini/skills"},
		{&JetBrains{}, ".junie/skills", ".junie/skills"},
	}
	for _, tc := range cases {
		t.Run(tc.host.Slug(), func(t *testing.T) {
			got, err := tc.host.SkillDir(ScopeUser)
			if err != nil {
				t.Fatalf("user scope: %v", err)
			}
			if want := filepath.Join(home, filepath.FromSlash(tc.user), "dbgorilla"); got != want {
				t.Errorf("user scope = %q, want %q", got, want)
			}

			got, err = tc.host.SkillDir(ScopeProject)
			if err != nil {
				t.Fatalf("project scope: %v", err)
			}
			if !strings.HasSuffix(got, filepath.Join(filepath.FromSlash(tc.project), "dbgorilla")) {
				t.Errorf("project scope = %q, want a path ending in %s/dbgorilla", got, tc.project)
			}
			if strings.HasPrefix(got, home) {
				t.Errorf("project scope resolved into the home directory: %q", got)
			}
		})
	}

	t.Run("no home means no user-scope skill", func(t *testing.T) {
		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "")
		if _, err := (&ClaudeCode{}).SkillDir(ScopeUser); err == nil {
			t.Error("expected an error with no resolvable home directory")
		}
	})
}

// TestEveryWriterIsASkillHost keeps the two from drifting: a client whose
// MCP config we write gets the skill that tells the agent to use it. A new
// Writer that cannot host skills needs a deliberate exemption here, not a
// quiet omission.
func TestEveryWriterIsASkillHost(t *testing.T) {
	for _, a := range Registry {
		_, writer := a.(Writer)
		_, host := a.(SkillHost)
		if writer && !host {
			t.Errorf("%s writes MCP config but does not host the skill", a.Slug())
		}
		if host && !writer {
			t.Errorf("%s hosts the skill but has no MCP config to go with it", a.Slug())
		}
	}
}

func TestInstallSkill_IsIdempotentAndSelfUpdating(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, ".claude", "skills", "dbgorilla", "SKILL.md")

	res, err := InstallSkill(&ClaudeCode{}, ScopeUser)
	if err != nil {
		t.Fatalf("first install: %v", err)
	}
	if !res.Created || res.Path != path {
		t.Errorf("first install = %+v, want Created at %s", res, path)
	}
	if data, _ := os.ReadFile(path); string(data) != skillBody {
		t.Error("installed file does not match the shipped skill")
	}

	// Running setup-ide again must not churn the file or say anything new.
	res, err = InstallSkill(&ClaudeCode{}, ScopeUser)
	if err != nil {
		t.Fatalf("second install: %v", err)
	}
	if !res.NoOp {
		t.Errorf("second install = %+v, want a no-op", res)
	}

	// An older copy is replaced whole, not merged or left alone.
	if err := os.WriteFile(path, []byte("stale from an older release\n"), 0644); err != nil {
		t.Fatal(err)
	}
	res, err = InstallSkill(&ClaudeCode{}, ScopeUser)
	if err != nil {
		t.Fatalf("third install: %v", err)
	}
	if !res.Updated {
		t.Errorf("third install = %+v, want Updated", res)
	}
	if data, _ := os.ReadFile(path); string(data) != skillBody {
		t.Error("stale skill was not replaced")
	}
}

func TestRemoveSkill(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".claude", "skills", "dbgorilla")

	res, err := RemoveSkill(&ClaudeCode{}, ScopeUser)
	if err != nil {
		t.Fatalf("removing what was never installed: %v", err)
	}
	if !res.Absent {
		t.Errorf("= %+v, want Absent when nothing is installed", res)
	}

	if _, err := InstallSkill(&ClaudeCode{}, ScopeUser); err != nil {
		t.Fatal(err)
	}
	if res, err = RemoveSkill(&ClaudeCode{}, ScopeUser); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if res.Absent {
		t.Error("reported nothing to remove when the skill was installed")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("%s still exists after removal", dir)
	}
	// Removal must not take the user's other skills with it.
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills")); err != nil {
		t.Errorf("the skills directory itself was removed: %v", err)
	}
}

// TestSkillPathFailures covers the cases where the skill cannot be placed at
// all. Each is reported rather than silently skipped, because a skill the user
// believes is installed and is not is worse than a visible failure.
func TestSkillPathFailures(t *testing.T) {
	noHome := func(t *testing.T) {
		t.Helper()
		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "")
	}

	t.Run("no resolvable home directory", func(t *testing.T) {
		noHome(t)
		if _, err := InstallSkill(&ClaudeCode{}, ScopeUser); err == nil {
			t.Error("install should surface the same failure")
		}
		if _, err := RemoveSkill(&ClaudeCode{}, ScopeUser); err == nil {
			t.Error("removal should surface the same failure")
		}
	})

	t.Run("the skill path is not a file", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		// Something else already owns the name. Reading it fails with
		// something that is not "does not exist", so we must not treat it as
		// a fresh install and write over it.
		if err := os.MkdirAll(filepath.Join(home, ".claude", "skills", "dbgorilla", "SKILL.md"), 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := InstallSkill(&ClaudeCode{}, ScopeUser); err == nil {
			t.Error("want an error when the skill path is not a readable file")
		}
	})

	t.Run("the skills directory is not a directory", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		if err := os.MkdirAll(filepath.Join(home, ".claude"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, ".claude", "skills"), []byte("not a dir"), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := InstallSkill(&ClaudeCode{}, ScopeUser); err == nil {
			t.Error("want an error when the skills path cannot be a directory")
		}
	})
}

// The password sign-in command is written once, in auth.PasswordSignInCommand.
// The skill and the README carry copies a reader sees without running the CLI;
// this holds them to the same text so the instructions cannot drift apart.
func TestSignInCommandMatchesEverywhere(t *testing.T) {
	want := auth.PasswordSignInCommand("", "")
	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"skill": skillBody, "README.md": string(readme)} {
		if !strings.Contains(text, want) {
			t.Errorf("%s does not contain the sign-in command %s", name, want)
		}
		if strings.Contains(text, "| dbgorilla login") {
			t.Errorf("%s pipes into dbgorilla login; the password is typed in the user's own terminal", name)
		}
	}
}
