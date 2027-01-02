package remote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/byteink/ssd/config"
	"github.com/byteink/ssd/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func newTestConfig() *config.Config {
	return &config.Config{
		Name:       "myapp",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
	}
}

func TestNewClient(t *testing.T) {
	cfg := newTestConfig()
	client := NewClient(cfg)

	assert.NotNil(t, client)
	assert.Equal(t, "testserver", client.server)
	assert.NotNil(t, client.executor)
}

func TestNewClientWithExecutor(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	assert.NotNil(t, client)
	assert.Equal(t, "testserver", client.server)
	assert.Equal(t, mockExec, client.executor)
}

func TestClient_SSH_Success(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", []string{"testserver", "echo hello"}).Return("hello\n", nil)

	output, err := client.SSH(context.Background(), "echo hello")

	require.NoError(t, err)
	assert.Equal(t, "hello\n", output)
	mockExec.AssertExpectations(t)
}

func TestClient_SSH_Error(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.Anything).Return("", errors.New("connection refused"))

	_, err := client.SSH(context.Background(), "echo hello")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "ssh command failed")
	assert.Contains(t, err.Error(), "connection refused")
}

func TestClient_SSHInteractive_Success(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", []string{"testserver", "docker ps"}).Return(nil)

	err := client.SSHInteractive(context.Background(), "docker ps")

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_SSHInteractive_Error(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.Anything).Return(errors.New("command failed"))

	err := client.SSHInteractive(context.Background(), "docker ps")

	require.Error(t, err)
}

func TestClient_Rsync(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)
	client.findGitRoot = func(dir string) (string, error) {
		return dir, nil // pretend dir is the git root
	}

	mockExec.On("RunInteractive", "bash", mock.MatchedBy(func(args []string) bool {
		if len(args) != 2 || args[0] != "-c" {
			return false
		}
		pipeline := args[1]
		return strings.Contains(pipeline, "git") &&
			strings.Contains(pipeline, "archive --format=tar HEAD") &&
			strings.Contains(pipeline, "ssh testserver") &&
			strings.Contains(pipeline, "tar xf - -C") &&
			strings.Contains(pipeline, "/remote/path") &&
			// Root context should NOT have --strip-components or -- path
			!strings.Contains(pipeline, "--strip-components") &&
			!strings.Contains(pipeline, " -- ")
	})).Return(nil)

	err := client.Rsync(context.Background(), "/local/path", "/remote/path")

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_Rsync_Subdirectory(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)
	client.findGitRoot = func(dir string) (string, error) {
		return "/project", nil // git root is the parent
	}

	mockExec.On("RunInteractive", "bash", mock.MatchedBy(func(args []string) bool {
		if len(args) != 2 || args[0] != "-c" {
			return false
		}
		pipeline := args[1]
		// Should archive only the subdirectory
		return strings.Contains(pipeline, "-- apps/api") &&
			// Should strip 2 components (apps/api)
			strings.Contains(pipeline, "--strip-components=2")
	})).Return(nil)

	err := client.Rsync(context.Background(), "/project/apps/api", "/remote/path")

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

// TestClient_Rsync_ResolvesSymlinkedContext guards a macOS/CI regression: when
// the context path traverses a symlink (e.g. /var -> /private/var, or a /tmp
// build dir), `git rev-parse --show-toplevel` returns the canonical path while
// the caller's localPath is unresolved. filepath.Rel then emits a `../../`
// traversal that `git archive --` rejects ("is outside repository"). Rsync must
// canonicalise localPath so the git-root-relative path stays inside the repo.
func TestClient_Rsync_ResolvesSymlinkedContext(t *testing.T) {
	realDir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(realDir, link))

	canonical, err := filepath.EvalSymlinks(realDir)
	require.NoError(t, err)

	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)
	// Mirror `git rev-parse --show-toplevel`: always the canonical root.
	client.findGitRoot = func(string) (string, error) { return canonical, nil }

	mockExec.On("RunInteractive", "bash", mock.MatchedBy(func(args []string) bool {
		if len(args) != 2 || args[0] != "-c" {
			return false
		}
		pipeline := args[1]
		// Context resolves onto the git root: no upward traversal, root context.
		return !strings.Contains(pipeline, "..") &&
			!strings.Contains(pipeline, "--strip-components") &&
			!strings.Contains(pipeline, " -- ")
	})).Return(nil)

	require.NoError(t, client.Rsync(context.Background(), link, "/remote/path"))
	mockExec.AssertExpectations(t)
}

func TestClient_Rsync_GitRootError(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)
	client.findGitRoot = func(dir string) (string, error) {
		return "", fmt.Errorf("not a git repository")
	}

	err := client.Rsync(context.Background(), "/local/path", "/remote/path")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to find git root")
}

func TestClient_GetCurrentVersion_NewFormat(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	composeContent := `services:
  myapp:
    image: ssd-myapp-myapp:5
    ports:
      - "8080:8080"`

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		return strings.Contains(args[1], "cat") && strings.Contains(args[1], "compose.yaml")
	})).Return(composeContent, nil)

	version, err := client.GetCurrentVersion(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 5, version)
}

func TestClient_GetCurrentVersion_NoMatch(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	composeContent := `services:
  app:
    image: nginx:latest`

	mockExec.On("Run", "ssh", mock.Anything).Return(composeContent, nil)

	version, err := client.GetCurrentVersion(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 0, version)
}

func TestClient_GetCurrentVersion_EmptyFile(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.Anything).Return("", nil)

	version, err := client.GetCurrentVersion(context.Background())

	require.Error(t, err)
	assert.Equal(t, 0, version)
}

func TestClient_GetCurrentVersion_MultiDigit(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	composeContent := `services:
  myapp:
    image: ssd-myapp-myapp:123`

	mockExec.On("Run", "ssh", mock.Anything).Return(composeContent, nil)

	version, err := client.GetCurrentVersion(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 123, version)
}

func TestClient_BuildImage(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "cd /tmp/build123") &&
			strings.Contains(cmd, "docker build") &&
			strings.Contains(cmd, "-t ssd-myapp-myapp:5") &&
			strings.Contains(cmd, "-f Dockerfile")
	})).Return(nil)

	err := client.BuildImage(context.Background(), "/tmp/build123", 5, nil, nil)

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_BuildImage_CustomDockerfile(t *testing.T) {
	cfg := &config.Config{
		Name:       "myapp",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "docker/Dockerfile.prod",
	}
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "-f docker/Dockerfile.prod")
	})).Return(nil)

	err := client.BuildImage(context.Background(), "/tmp/build", 1, nil, nil)

	require.NoError(t, err)
}

func TestClient_BuildImage_WithTarget(t *testing.T) {
	cfg := &config.Config{
		Name:       "myapp",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Target:     "production",
	}
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "docker build") &&
			strings.Contains(cmd, "-t ssd-myapp-myapp:3") &&
			strings.Contains(cmd, "--target production")
	})).Return(nil)

	err := client.BuildImage(context.Background(), "/tmp/build", 3, nil, nil)

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_BuildImage_NoTarget(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "docker build") &&
			!strings.Contains(cmd, "--target")
	})).Return(nil)

	err := client.BuildImage(context.Background(), "/tmp/build", 1, nil, nil)

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_UpdateManifest(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Single sed call to update image tag in-place
	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "sed -i") &&
			strings.Contains(cmd, "ssd-myapp-myapp") &&
			strings.Contains(cmd, ":5") &&
			strings.Contains(cmd, "/stacks/myapp/compose.yaml")
	})).Return("", nil)

	err := client.UpdateManifest(context.Background(), 5)

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_UpdateManifest_SedError(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.Anything).Return("", errors.New("sed failed"))

	err := client.UpdateManifest(context.Background(), 5)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to update compose.yaml")
}

func TestClient_RestartStack(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "cd /stacks/myapp") &&
			strings.Contains(cmd, "docker compose up -d")
	})).Return(nil)

	err := client.RestartStack(context.Background())

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_GetStatus_WholeStack(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	output := `{"Service":"app","State":"running","Status":"Up 5 minutes","Image":"ssd-myapp-app:3"}`
	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "cd /stacks/myapp") &&
			strings.Contains(cmd, "docker compose ps --all --format json") &&
			!strings.Contains(cmd, "--all --format json ") // no service filter appended
	})).Return(output, nil)

	rows, err := client.GetStatus(context.Background(), "")

	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "app", rows[0].Service)
	assert.Equal(t, "5m", rows[0].Uptime)
	assert.Equal(t, "3", rows[0].Version)
}

func TestClient_GetStatus_SingleService(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		return strings.Contains(args[1], "docker compose ps --all --format json -- web")
	})).Return("", nil)

	rows, err := client.GetStatus(context.Background(), "web")

	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestClient_GetLogs_NoFollow(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "docker compose logs") &&
			!strings.Contains(cmd, "-f") &&
			strings.Contains(cmd, "--tail 100")
	})).Return(nil)

	err := client.GetLogs(context.Background(), false, 100)

	require.NoError(t, err)
}

func TestClient_GetLogs_WithFollow(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "docker compose logs") &&
			strings.Contains(cmd, "-f")
	})).Return(nil)

	err := client.GetLogs(context.Background(), true, 0)

	require.NoError(t, err)
}

func TestClient_Cleanup(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", []string{"testserver", "rm -rf /tmp/build123"}).Return("", nil)

	err := client.Cleanup(context.Background(), "/tmp/build123")

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_Cleanup_InvalidPath(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	err := client.Cleanup(context.Background(), "/var/lib/something")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "path must start with /tmp/")
	mockExec.AssertNotCalled(t, "Run")
}

func TestClient_Cleanup_EmptyPath(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	err := client.Cleanup(context.Background(), "")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "path cannot be empty")
	mockExec.AssertNotCalled(t, "Run")
}

func TestClient_Cleanup_PathTraversal(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	err := client.Cleanup(context.Background(), "/tmp/../etc/passwd")

	require.Error(t, err)
	// Path gets normalized to /etc/passwd by filepath.Clean, which fails the /tmp/ prefix check
	assert.Contains(t, err.Error(), "path must start with /tmp/")
	mockExec.AssertNotCalled(t, "Run")
}

func TestClient_MakeTempDir(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", []string{"testserver", "mktemp -d"}).Return("/tmp/tmp.abc123\n", nil)

	dir, err := client.MakeTempDir(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "/tmp/tmp.abc123", dir) // Trimmed
	mockExec.AssertExpectations(t)
}

func TestClient_MakeTempDir_Error(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.Anything).Return("", errors.New("disk full"))

	_, err := client.MakeTempDir(context.Background())

	require.Error(t, err)
}

// Test that Client implements RemoteClient interface
func TestClient_ImplementsRemoteClient(t *testing.T) {
	cfg := newTestConfig()
	var _ RemoteClient = NewClient(cfg)
}

func TestValidateTempPath_Success(t *testing.T) {
	tests := []struct {
		name string
		path string
	}{
		{"simple temp path", "/tmp/ssd-build-123"},
		{"nested temp path", "/tmp/ssd/build/abc"},
		{"with hyphens", "/tmp/my-temp-dir"},
		{"with underscores", "/tmp/my_temp_dir"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateTempPath(tt.path)
			assert.NoError(t, err)
		})
	}
}

func TestValidateTempPath_EmptyPath(t *testing.T) {
	err := ValidateTempPath("")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "path cannot be empty")
}

func TestValidateTempPath_NotInTmp(t *testing.T) {
	tests := []struct {
		name string
		path string
	}{
		{"root path", "/var/lib/something"},
		{"home path", "/home/user/temp"},
		{"relative path", "tmp/something"},
		{"current dir", "./tmp/something"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateTempPath(tt.path)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "path must start with /tmp/")
		})
	}
}

func TestValidateTempPath_ContainsDotDot(t *testing.T) {
	tests := []struct {
		name string
		path string
	}{
		{"direct parent ref", "/tmp/../etc/passwd"},
		{"nested parent ref", "/tmp/foo/../../../etc"},
		{"normalized to parent", "/tmp/foo/bar/../../.."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateTempPath(tt.path)
			require.Error(t, err)
			// These paths get normalized by filepath.Clean to paths outside /tmp/
			// So they fail the prefix check, not the ".." check
			assert.Contains(t, err.Error(), "path must start with /tmp/")
		})
	}
}

func TestValidateTempPath_NormalizedPath(t *testing.T) {
	// Path with redundant slashes should still validate if it's in /tmp
	err := ValidateTempPath("/tmp//ssd-build//123")
	assert.NoError(t, err)
}

func TestClient_BuildImage_WithBuildArgs(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		// Sorted keys keep the command deterministic across deploys.
		accountAt := strings.Index(cmd, "--build-arg ACCOUNT_ID=42")
		licenseAt := strings.Index(cmd, "--build-arg 'LICENSE_KEY=abc 123'")
		return strings.Contains(cmd, "docker build") &&
			accountAt >= 0 && licenseAt > accountAt
	})).Return(nil)

	err := client.BuildImage(context.Background(), "/tmp/build", 1, map[string]string{
		"LICENSE_KEY": "abc 123",
		"ACCOUNT_ID":  "42",
	}, nil)

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

// A value carrying shell metacharacters must reach docker verbatim, never
// as a command the server evaluates.
func TestClient_BuildImage_BuildArgValueIsShellEscaped(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return !strings.Contains(cmd, "$(id)") || strings.Contains(cmd, "'TOKEN=$(id)'")
	})).Return(nil)

	err := client.BuildImage(context.Background(), "/tmp/build", 1, map[string]string{"TOKEN": "$(id)"}, nil)

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_BuildImage_NoBuildArgs(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		return !strings.Contains(args[len(args)-1], "--build-arg")
	})).Return(nil)

	err := client.BuildImage(context.Background(), "/tmp/build", 1, nil, nil)

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_BuildImage_WithBuildSecrets(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "--secret id=LICENSE_KEY,src=") &&
			strings.Contains(cmd, "DOCKER_BUILDKIT=1") &&
			strings.Contains(cmd, "mktemp -d") &&
			strings.Contains(cmd, "trap") &&
			// The value reaches the server base64-encoded, never as plain text.
			!strings.Contains(cmd, "abc123xyz")
	})).Return(nil)

	err := client.BuildImage(context.Background(), "/tmp/build", 1, nil,
		map[string]string{"LICENSE_KEY": "abc123xyz"})

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

// No secrets: no temp dir, no trap, no BuildKit pin — the plain build command.
func TestClient_BuildImage_NoBuildSecrets(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return !strings.Contains(cmd, "--secret") && !strings.Contains(cmd, "mktemp")
	})).Return(nil)

	require.NoError(t, client.BuildImage(context.Background(), "/tmp/build", 1, nil, nil))
	mockExec.AssertExpectations(t)
}

// Secret files must never land inside the build context: `COPY . .` would
// bake them into the image, which is the whole thing --secret prevents.
func TestClient_BuildImage_SecretsLiveOutsideBuildContext(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return !strings.Contains(cmd, "mktemp -d -p /tmp/build") &&
			!strings.Contains(cmd, "/tmp/build/")
	})).Return(nil)

	require.NoError(t, client.BuildImage(context.Background(), "/tmp/build", 1, nil,
		map[string]string{"LICENSE_KEY": "abc123xyz"}))
	mockExec.AssertExpectations(t)
}
