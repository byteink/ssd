//go:build integration

package remote

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/byteink/ssd/config"
	"github.com/byteink/ssd/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type SSHIntegrationSuite struct {
	suite.Suite
	ctx       context.Context
	cancel    context.CancelFunc
	container *testhelpers.SSHContainer
	sshConfig string
}

func (s *SSHIntegrationSuite) SetupSuite() {
	s.ctx, s.cancel = context.WithTimeout(context.Background(), 5*time.Minute)

	container, err := testhelpers.StartSSHContainer(s.ctx, s.T())
	require.NoError(s.T(), err, "Failed to start SSH container")
	s.container = container

	// Write SSH config file
	sshConfig, err := container.WriteSSHConfig("testserver")
	require.NoError(s.T(), err, "Failed to write SSH config")
	s.sshConfig = sshConfig
}

func (s *SSHIntegrationSuite) TearDownSuite() {
	if s.container != nil {
		s.container.Cleanup(s.ctx)
	}
	s.cancel()
}

func (s *SSHIntegrationSuite) newClient() *Client {
	cfg := &config.Config{
		Name:       "testapp",
		Server:     "testserver",
		Stack:      "/tmp/stacks/testapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
	}

	executor := &testhelpers.SSHConfigExecutor{ConfigPath: s.sshConfig}
	return NewClientWithExecutor(cfg, executor)
}

func (s *SSHIntegrationSuite) TestSSH_BasicCommand() {
	client := s.newClient()

	output, err := client.SSH(context.Background(), "echo hello")
	require.NoError(s.T(), err)
	assert.Equal(s.T(), "hello\n", output)
}

func (s *SSHIntegrationSuite) TestSSH_MultipleCommands() {
	client := s.newClient()

	output, err := client.SSH(context.Background(), "echo one && echo two")
	require.NoError(s.T(), err)
	assert.Contains(s.T(), output, "one")
	assert.Contains(s.T(), output, "two")
}

func (s *SSHIntegrationSuite) TestMakeTempDir() {
	client := s.newClient()

	dir, err := client.MakeTempDir(context.Background())
	require.NoError(s.T(), err)
	assert.True(s.T(), strings.HasPrefix(dir, "/tmp/"))

	// Verify directory exists
	output, err := client.SSH(context.Background(), "ls -d "+dir)
	require.NoError(s.T(), err)
	assert.Contains(s.T(), output, dir)

	// Cleanup
	err = client.Cleanup(context.Background(), dir)
	require.NoError(s.T(), err)
}

func (s *SSHIntegrationSuite) TestCleanup() {
	client := s.newClient()

	// Create a directory and file
	dir, err := client.MakeTempDir(context.Background())
	require.NoError(s.T(), err)

	_, err = client.SSH(context.Background(), "touch "+dir+"/testfile && mkdir "+dir+"/subdir")
	require.NoError(s.T(), err)

	// Cleanup
	err = client.Cleanup(context.Background(), dir)
	require.NoError(s.T(), err)

	// Verify it's gone
	output, _ := client.SSH(context.Background(), "ls "+dir+" 2>&1 || echo 'DELETED'")
	assert.Contains(s.T(), output, "DELETED")
}

func (s *SSHIntegrationSuite) TestGetCurrentVersion_NoComposeFile() {
	client := s.newClient()

	// Ensure no compose.yaml exists
	_, _ = client.SSH(context.Background(), "rm -rf /tmp/stacks/testapp")

	exists, err := client.StackExists(s.ctx)
	require.NoError(s.T(), err)
	require.False(s.T(), exists)
	version, err := client.GetCurrentVersion(s.ctx)
	require.Error(s.T(), err)
	assert.Equal(s.T(), 0, version)
}

func (s *SSHIntegrationSuite) TestGetCurrentVersion_WithComposeFile() {
	client := s.newClient()

	// Create stack directory and compose file using heredoc for reliable multi-line content
	// Image format: ssd-{project}-{name} where project=testapp, name=testapp
	_, err := client.SSH(context.Background(), "mkdir -p /tmp/stacks/testapp")
	require.NoError(s.T(), err)
	_, err = client.SSH(context.Background(), `cat > /tmp/stacks/testapp/compose.yaml << 'EOF'
services:
  testapp:
    image: ssd-testapp-testapp:7
    ports:
      - "8080:8080"
EOF`)
	require.NoError(s.T(), err)

	version, err := client.GetCurrentVersion(context.Background())
	require.NoError(s.T(), err)
	assert.Equal(s.T(), 7, version)

	// Cleanup
	_, _ = client.SSH(context.Background(), "rm -rf /tmp/stacks/testapp")
}

func (s *SSHIntegrationSuite) TestManifestBecomesUnreadable() {
	client := s.newClient()
	_, err := client.SSH(s.ctx, "mkdir -p /tmp/stacks/testapp && echo 'services: {testapp: {image: ssd-testapp-testapp:4}}' > /tmp/stacks/testapp/compose.yaml")
	require.NoError(s.T(), err)
	v, err := client.GetCurrentVersion(s.ctx)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 4, v)
	s.T().Cleanup(func() {
		_, err := client.SSH(s.ctx, "unlink /tmp/stacks/testapp/compose.yaml")
		assert.NoError(s.T(), err)
	})
	_, err = client.SSH(s.ctx, "chmod 000 /tmp/stacks/testapp/compose.yaml")
	require.NoError(s.T(), err)
	_, err = client.ReadManifest(s.ctx)
	require.Error(s.T(), err, "a stale cached copy must not mask a failed read")
}

func (s *SSHIntegrationSuite) TestUpdateManifest() {
	client := s.newClient()

	// Create stack directory and compose file using heredoc for reliable multi-line content
	// Image format: ssd-{project}-{name} where project=testapp, name=testapp
	_, err := client.SSH(context.Background(), "mkdir -p /tmp/stacks/testapp")
	require.NoError(s.T(), err)
	_, err = client.SSH(context.Background(), `cat > /tmp/stacks/testapp/compose.yaml << 'EOF'
services:
  testapp:
    image: ssd-testapp-testapp:1
    ports:
      - "8080:8080"
EOF`)
	require.NoError(s.T(), err)

	// Update to version 2
	err = client.UpdateManifest(context.Background(), 2)
	require.NoError(s.T(), err)

	// Verify
	output, err := client.SSH(context.Background(), "cat /tmp/stacks/testapp/compose.yaml")
	require.NoError(s.T(), err)
	assert.Contains(s.T(), output, "ssd-testapp-testapp:2")
	assert.NotContains(s.T(), output, "ssd-testapp-testapp:1")

	// Cleanup
	_, _ = client.SSH(context.Background(), "rm -rf /tmp/stacks/testapp")
}

func (s *SSHIntegrationSuite) TestCreateEnvFile() {
	client := s.newClient()

	// Ensure stack directory exists
	_, err := client.SSH(context.Background(), "mkdir -p /tmp/stacks/testapp")
	require.NoError(s.T(), err)

	// Create env file - creates {serviceName}.env
	err = client.CreateEnvFile(context.Background(), "myservice")
	require.NoError(s.T(), err)

	// Verify file exists
	output, err := client.SSH(context.Background(), "ls -la /tmp/stacks/testapp/myservice.env")
	require.NoError(s.T(), err)
	assert.Contains(s.T(), output, "myservice.env")

	// Verify permissions are 600
	output, err = client.SSH(context.Background(), "stat -c %a /tmp/stacks/testapp/myservice.env 2>/dev/null || stat -f %A /tmp/stacks/testapp/myservice.env")
	require.NoError(s.T(), err)
	assert.Contains(s.T(), strings.TrimSpace(output), "600")

	// Verify file is empty
	output, err = client.SSH(context.Background(), "cat /tmp/stacks/testapp/myservice.env")
	require.NoError(s.T(), err)
	assert.Equal(s.T(), "", output)

	// Test idempotency - call again
	err = client.CreateEnvFile(context.Background(), "myservice")
	require.NoError(s.T(), err)

	// Verify still empty and still 600
	output, err = client.SSH(context.Background(), "cat /tmp/stacks/testapp/myservice.env")
	require.NoError(s.T(), err)
	assert.Equal(s.T(), "", output)

	output, err = client.SSH(context.Background(), "stat -c %a /tmp/stacks/testapp/myservice.env 2>/dev/null || stat -f %A /tmp/stacks/testapp/myservice.env")
	require.NoError(s.T(), err)
	assert.Contains(s.T(), strings.TrimSpace(output), "600")

	// Cleanup
	_, _ = client.SSH(context.Background(), "rm -rf /tmp/stacks/testapp")
}

func TestSSHIntegrationSuite(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration tests in short mode")
	}
	suite.Run(t, new(SSHIntegrationSuite))
}

// Exercise real Compose resolution offline. Intercept the final plugin
// invocation so the test never contacts a daemon or launches a container.
func TestRolloutDependencyOverride(t *testing.T) {
	dir := t.TempDir()
	const manifest = `services:
  backend:
    image: ssd-test-backend:4
  web:
    image: ssd-test-web:9
    env_file: ./web.env
    depends_on:
      backend: {condition: service_healthy}
`
	path := filepath.Join(dir, "compose.yaml")
	require.NoError(t, os.WriteFile(path, []byte(manifest), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web.env"), []byte("VALUE=fixture\n"), 0600))
	const guard = `
docker() {
  case "$1" in
    compose) command docker "$@" ;;
    rollout) shift; command docker compose "$1" "$2" "$3" "$4" config "$5" ;;
    *) exit 97 ;;
  esac
}
`
	cmd := exec.CommandContext(t.Context(), "sh", "-c", guard+isolatedRollout(dir, "web"))
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "DOCKER_HOST=unix://" + filepath.Join(dir, "absent.sock")}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Contains(t, string(out), "ssd-test-web:9")
	require.NotContains(t, string(out), "backend")
	original, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, manifest, string(original))
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, file := range files {
		require.False(t, strings.HasPrefix(file.Name(), ".ssd-rollout."))
	}
}
