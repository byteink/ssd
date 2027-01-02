package remote

import (
	"context"
	"errors"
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

func TestClient_StackExists_True(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Mock the SSH command that checks directory and compose.yaml existence
	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "test -d /stacks/myapp") &&
			strings.Contains(cmd, "test -f /stacks/myapp/compose.yaml") &&
			strings.Contains(cmd, "echo yes") &&
			strings.Contains(cmd, "echo no")
	})).Return("yes\n", nil)

	exists, err := client.StackExists(context.Background())

	require.NoError(t, err)
	assert.True(t, exists)
	mockExec.AssertExpectations(t)
}

func TestClient_StackExists_False_NoDirectory(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Stack directory doesn't exist
	mockExec.On("Run", "ssh", mock.Anything).Return("no\n", nil)

	exists, err := client.StackExists(context.Background())

	require.NoError(t, err)
	assert.False(t, exists)
}

func TestClient_StackExists_False_NoComposeFile(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Directory exists but compose.yaml doesn't
	mockExec.On("Run", "ssh", mock.Anything).Return("no\n", nil)

	exists, err := client.StackExists(context.Background())

	require.NoError(t, err)
	assert.False(t, exists)
}

func TestClient_StackExists_SSHError(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// SSH command fails
	mockExec.On("Run", "ssh", mock.Anything).Return("", errors.New("connection refused"))

	_, err := client.StackExists(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "ssh command failed")
}

func TestClient_StackExists_EmptyOutput(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Empty output must not initialize a stack
	mockExec.On("Run", "ssh", mock.Anything).Return("", nil)

	exists, err := client.StackExists(context.Background())

	require.Error(t, err)
	assert.False(t, exists)
}

func TestClient_StackExists_UnexpectedOutput(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Unexpected output must not initialize a stack
	mockExec.On("Run", "ssh", mock.Anything).Return("maybe\n", nil)

	exists, err := client.StackExists(context.Background())

	require.Error(t, err)
	assert.False(t, exists)
}

func TestClient_IsServiceRunning_Running(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Docker compose ps returns JSON with State "running"
	composeJSON := `{"Name":"myapp-web-1","Service":"web","State":"running","Publishers":[{"URL":"0.0.0.0","TargetPort":8080,"PublishedPort":8080,"Protocol":"tcp"}]}`

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "cd /stacks/myapp") &&
			strings.Contains(cmd, "docker compose ps --format json") &&
			strings.Contains(cmd, "web")
	})).Return(composeJSON, nil)

	isRunning, err := client.IsServiceRunning(context.Background(), "web")

	require.NoError(t, err)
	assert.True(t, isRunning)
	mockExec.AssertExpectations(t)
}

func TestClient_IsServiceRunning_Stopped(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Docker compose ps returns JSON with State "exited"
	composeJSON := `{"Name":"myapp-web-1","Service":"web","State":"exited","ExitCode":0}`

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "docker compose ps --format json")
	})).Return(composeJSON, nil)

	isRunning, err := client.IsServiceRunning(context.Background(), "web")

	require.NoError(t, err)
	assert.False(t, isRunning)
}

func TestClient_IsServiceRunning_Missing(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Docker compose ps returns empty when service doesn't exist
	mockExec.On("Run", "ssh", mock.Anything).Return("", nil)

	isRunning, err := client.IsServiceRunning(context.Background(), "nonexistent")

	require.NoError(t, err)
	assert.False(t, isRunning)
}

func TestClient_IsServiceRunning_SSHError(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// SSH command fails
	mockExec.On("Run", "ssh", mock.Anything).Return("", errors.New("connection refused"))

	_, err := client.IsServiceRunning(context.Background(), "web")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "ssh command failed")
}

func TestClient_IsServiceRunning_InvalidJSON(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Docker compose ps returns invalid JSON
	mockExec.On("Run", "ssh", mock.Anything).Return("not json", nil)

	isRunning, err := client.IsServiceRunning(context.Background(), "web")

	require.Error(t, err)
	assert.False(t, isRunning) // Invalid JSON treated as not running
}

func TestClient_IsServiceRunning_EmptyState(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// JSON with no State field
	composeJSON := `{"Name":"myapp-web-1","Service":"web"}`

	mockExec.On("Run", "ssh", mock.Anything).Return(composeJSON, nil)

	isRunning, err := client.IsServiceRunning(context.Background(), "web")

	require.Error(t, err)
	assert.False(t, isRunning) // No state means not running
}

func TestClient_EnsureNetwork_CreateSuccess(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "docker network create mynetwork 2>/dev/null || true")
	})).Return("", nil)

	err := client.EnsureNetwork(context.Background(), "mynetwork")

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_EnsureNetwork_AlreadyExists(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Even if network exists, the command should succeed (idempotent)
	mockExec.On("Run", "ssh", mock.Anything).Return("", nil)

	err := client.EnsureNetwork(context.Background(), "existing-network")

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_EnsureNetwork_SSHError(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.Anything).Return("", errors.New("connection refused"))

	err := client.EnsureNetwork(context.Background(), "mynetwork")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "ssh command failed")
}

func TestClient_EnsureNetwork_EmptyName(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Empty network name should still call docker (docker will handle validation)
	mockExec.On("Run", "ssh", mock.Anything).Return("", nil)

	err := client.EnsureNetwork(context.Background(), "")

	require.NoError(t, err)
}

func TestClient_CreateStack_Success(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	composeContent := `services:
  web:
    image: nginx:latest
    ports:
      - "80:80"
`

	// First call: mkdir -p
	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "mkdir -p /stacks/myapp")
	})).Return("", nil).Once()

	// Second call: write temp file
	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "compose.yaml.tmp") &&
			strings.Contains(cmd, "services:") &&
			strings.Contains(cmd, "nginx:latest")
	})).Return("", nil).Once()

	// Third call: validate with docker compose config
	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "cd /stacks/myapp") &&
			strings.Contains(cmd, "docker compose -f compose.yaml.tmp config")
	})).Return("", nil).Once()

	// Fourth call: move tmp to final
	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "mv /stacks/myapp/compose.yaml.tmp /stacks/myapp/compose.yaml")
	})).Return("", nil).Once()

	err := client.CreateStack(context.Background(), composeContent)

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_CreateStack_MkdirFails(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "mkdir")
	})).Return("", errors.New("permission denied"))

	err := client.CreateStack(context.Background(), "services:\n  web:\n    image: nginx")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create stack directory")
}

func TestClient_CreateStack_WriteFileFails(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "mkdir")
	})).Return("", nil).Once()

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "compose.yaml.tmp")
	})).Return("", errors.New("disk full"))

	err := client.CreateStack(context.Background(), "services:\n  web:\n    image: nginx")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to write compose.yaml.tmp")
}

func TestClient_CreateStack_ValidationFails(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	invalidCompose := `invalid yaml content: [}`

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "mkdir")
	})).Return("", nil).Once()

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "compose.yaml.tmp") && !strings.Contains(cmd, "docker compose")
	})).Return("", nil).Once()

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "docker compose -f compose.yaml.tmp config")
	})).Return("", errors.New("yaml: invalid syntax"))

	err := client.CreateStack(context.Background(), invalidCompose)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "compose.yaml validation failed")
}

func TestClient_CreateStack_MoveFails(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "mkdir")
	})).Return("", nil).Once()

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "compose.yaml.tmp") && !strings.Contains(cmd, "docker compose")
	})).Return("", nil).Once()

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "docker compose -f compose.yaml.tmp config")
	})).Return("", nil).Once()

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[1]
		return strings.Contains(cmd, "mv") && strings.Contains(cmd, "compose.yaml.tmp")
	})).Return("", errors.New("operation not permitted"))

	err := client.CreateStack(context.Background(), "services:\n  web:\n    image: nginx")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to move compose.yaml.tmp to compose.yaml")
}

func TestClient_CreateStack_EmptyContent(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	err := client.CreateStack(context.Background(), "")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "compose content cannot be empty")
}

func TestClient_PullImage_Success(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "docker pull nginx:latest")
	})).Return(nil)

	err := client.PullImage(context.Background(), "nginx:latest")

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_PullImage_SSHError(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.Anything).Return(errors.New("connection refused"))

	err := client.PullImage(context.Background(), "nginx:latest")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection refused")
}

func TestClient_StartService_Success(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "cd /stacks/myapp") &&
			strings.Contains(cmd, "docker compose up -d --no-deps --force-recreate web")
	})).Return(nil)

	err := client.StartService(context.Background(), "web")

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_StartService_SSHError(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("RunInteractive", "ssh", mock.Anything).Return(errors.New("connection refused"))

	err := client.StartService(context.Background(), "web")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection refused")
}

func TestClient_RolloutService_InstallsPluginThenRolls(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// First call: install docker-rollout plugin (idempotent)
	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "docker-rollout") &&
			strings.Contains(cmd, "curl -fsSL")
	})).Return("", nil)

	// Second call: docker rollout
	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "cd /stacks/myapp") &&
			strings.Contains(cmd, "docker rollout myapp")
	})).Return(nil)

	err := client.RolloutService(context.Background(), "myapp")

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_RolloutService_PluginInstallFails(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "docker-rollout")
	})).Return("", errors.New("curl failed"))

	err := client.RolloutService(context.Background(), "myapp")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to ensure docker-rollout plugin")
}

func TestClient_RolloutService_RolloutFails(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "docker-rollout") &&
			strings.Contains(cmd, "curl -fsSL")
	})).Return("", nil)

	mockExec.On("RunInteractive", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "docker rollout")
	})).Return(errors.New("rollout failed"))

	err := client.RolloutService(context.Background(), "myapp")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "rollout failed")
}

func TestClient_CopyFiles_Success(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	// Create a temp file to copy
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "config.yaml")
	require.NoError(t, os.WriteFile(testFile, []byte("key: value"), 0644))

	files := map[string]string{testFile: "/app/config.yaml"}

	// Expect mkdir + base64-decoded write to stack dir
	mockExec.On("Run", "ssh", mock.MatchedBy(func(args []string) bool {
		cmd := args[len(args)-1]
		return strings.Contains(cmd, "mkdir -p") &&
			strings.Contains(cmd, "/stacks/myapp") &&
			strings.Contains(cmd, "base64 -d") &&
			strings.Contains(cmd, "/stacks/myapp/config.yaml")
	})).Return("", nil)

	err := client.CopyFiles(context.Background(), files)

	require.NoError(t, err)
	mockExec.AssertExpectations(t)
}

func TestClient_CopyFiles_Empty(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	err := client.CopyFiles(context.Background(), nil)

	require.NoError(t, err)
	// No SSH calls expected
	mockExec.AssertNotCalled(t, "Run", mock.Anything, mock.Anything)
}

func TestClient_CopyFiles_LocalFileNotFound(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	files := map[string]string{"/nonexistent/config.yaml": "/app/config.yaml"}

	err := client.CopyFiles(context.Background(), files)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read local file")
}

func TestClient_CopyFiles_SSHError(t *testing.T) {
	cfg := newTestConfig()
	mockExec := new(testhelpers.MockExecutor)
	client := NewClientWithExecutor(cfg, mockExec)

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "config.yaml")
	require.NoError(t, os.WriteFile(testFile, []byte("key: value"), 0644))

	files := map[string]string{testFile: "/app/config.yaml"}

	mockExec.On("Run", "ssh", mock.Anything).Return("", errors.New("permission denied"))

	err := client.CopyFiles(context.Background(), files)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to copy file")
}

func TestComposeReadFailureIsNotVersionZero(t *testing.T) {
	executor := new(testhelpers.MockExecutor)
	executor.On("Run", "ssh", mock.Anything).Return("", context.DeadlineExceeded)
	client := NewClientWithExecutor(newTestConfig(), executor)
	_, err := client.GetCurrentVersion(t.Context())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	executor.AssertCalled(t, "Run", "ssh", []string{"testserver", "cat /stacks/myapp/compose.yaml"})
}

func TestComposeRolloutIsolatesDependencies(t *testing.T) {
	cfg := newTestConfig()
	cfg.DependsOn = config.Dependencies{{Name: "backend"}}
	executor := new(testhelpers.MockExecutor)
	executor.On("Run", "ssh", mock.Anything).Return("", nil)
	executor.On("RunInteractive", "ssh", mock.Anything).Return(nil)
	client := NewClientWithExecutor(cfg, executor)
	require.NoError(t, client.RolloutService(t.Context(), "web"))
	cmd := executor.Calls[1].Arguments[1].([]string)[1]
	require.Contains(t, cmd, "depends_on: !reset []")
	require.Contains(t, cmd, "config --services")
	require.Contains(t, cmd, "docker rollout -f compose.yaml")
}

func TestComposeRunningCheckValidatesAllRows(t *testing.T) {
	for _, tc := range []struct {
		out string
		ok  bool
	}{
		{`[{"Service":"web","State":"running"}]`, true},
		{`{"Service":"web","State":"running"}
{"Service":"web","State":"exited"}`, true},
		{`{"Service":"backend","State":"running"}`, false},
		{`{"Service":"web","State":"running"}
bad`, false},
	} {
		executor := new(testhelpers.MockExecutor)
		executor.On("Run", "ssh", mock.Anything).Return(tc.out, nil)
		client := NewClientWithExecutor(newTestConfig(), executor)
		running, err := client.IsServiceRunning(t.Context(), "web")
		assert.Equal(t, tc.ok, running)
		assert.Equal(t, tc.ok, err == nil)
	}
}

func TestComposeStartRespectsConditions(t *testing.T) {
	for _, tc := range []struct {
		condition, status string
	}{
		{"service_healthy", `{"Service":"db","State":"running","Health":"unhealthy"}`},
		{"service_healthy", `{"Service":"db","State":"running","Health":"healthy"}
{"Service":"db","State":"running","Health":"unhealthy"}`},
		{"service_healthy", `{"Service":"db","State":"running"}`},
		{"service_completed_successfully", `{"Service":"db","State":"running","ExitCode":0}`},
		{"service_completed_successfully", `{"Service":"db","State":"exited","ExitCode":1}`},
		{"service_completed_successfully", `{"Service":"db","State":"exited"}`},
	} {
		cfg := newTestConfig()
		cfg.DependsOn = config.Dependencies{{Name: "db", Condition: tc.condition}}
		executor := new(testhelpers.MockExecutor)
		executor.On("Run", "ssh", mock.Anything).Return(tc.status, nil).Maybe()
		executor.On("RunInteractive", "ssh", mock.Anything).Return(nil).Maybe()
		c := NewClientWithExecutor(cfg, executor)
		for _, start := range []func(context.Context, string) error{c.StartService, c.RolloutService} {
			assert.ErrorContains(t, start(t.Context(), cfg.Name), tc.condition)
		}
		executor.AssertNumberOfCalls(t, "RunInteractive", 0)
	}
}

func TestComposeConditionEvidence(t *testing.T) {
	for _, tc := range []struct {
		condition, status string
		pending           bool
	}{
		{"service_completed_successfully", `{"Service":"db","State":"exited","ExitCode":0}`, false},
		{"service_healthy", `{"Service":"db","State":"running","Health":"healthy"}`, false},
		{"service_healthy", `{"Service":"db","State":"running","Health":"starting"}`, true},
	} {
		rows, err := decodeComposePS(tc.status)
		require.NoError(t, err)
		pending, err := conditionPending(rows, config.Dependency{Name: "db", Condition: tc.condition})
		require.NoError(t, err)
		assert.Equal(t, tc.pending, pending)
	}
}
