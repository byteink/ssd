//go:build integration && !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReleaseBuildStamp(t *testing.T) {
	hook, err := filepath.Abs(".github/check-build.sh")
	require.NoError(t, err)
	ignore, err := os.ReadFile(".gitignore")
	require.NoError(t, err)
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), name, args...).CombinedOutput()
		require.NoError(t, err, "%s", out)
		return strings.TrimSpace(string(out))
	}
	require.NoError(t, os.WriteFile(".gitignore", ignore, 0600))
	require.NoError(t, os.WriteFile("go.mod", []byte("module example.org/fixture\n\ngo 1.26.0\n"), 0600))
	require.NoError(t, os.WriteFile("main.go", []byte("package main\nfunc main() {}\n"), 0600))
	run("git", "init", "-q")
	run("git", "add", ".")
	run("git", "-c", "user.name=Test", "-c", "user.email=test@synthetic.invalid", "commit", "-qm", "fixture")
	revision := run("git", "rev-parse", "HEAD")
	require.NoError(t, os.Mkdir("dist", 0700))
	require.NoError(t, os.WriteFile("dist/metadata.json", []byte("{}"), 0600))
	require.Empty(t, run("git", "status", "--porcelain"))

	const bin = "dist/fixture"
	run("go", "build", "-buildvcs=true", "-o", bin, ".")
	run("sh", hook, bin, revision)
	reject := func(expected string) {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "sh", hook, bin, expected).CombinedOutput()
		require.Error(t, err, "%s", out)
	}
	reject(strings.Repeat("0", len(revision)))
	run("go", "build", "-buildvcs=false", "-o", bin, ".")
	reject(revision)
	for _, file := range []string{"untracked", "main.go"} {
		require.NoError(t, os.WriteFile(file, []byte("package main\nfunc main() {} // changed\n"), 0600))
		run("go", "build", "-buildvcs=true", "-o", bin, ".")
		reject(revision)
		require.NoError(t, os.Remove(file))
	}
}
