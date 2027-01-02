package deploy

import (
	"errors"
	"io"
	"testing"

	"github.com/byteink/ssd/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Restart tests

func TestRestart_Success(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StartService", "myapp").Return(nil)

	err := RestartWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
}

func TestRestart_Error(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StartService", "myapp").Return(errors.New("compose up failed"))

	err := RestartWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to restart service")
}

func TestRestart_LockReleasedOnError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StartService", "myapp").Return(errors.New("failed"))

	err := RestartWithClient(cfg, mockClient, nil)
	require.Error(t, err)

	// Lock should be released
	unlock, err := acquireLock(cfg.StackPath())
	require.NoError(t, err, "lock should be released after restart error")
	unlock()
}

// Rollback tests

func TestRollback_Success(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	// Current version is 5, rollback to 4
	mockClient.On("GetCurrentVersion").Return(5, nil)
	mockClient.On("UpdateManifest", 4).Return(nil)
	mockClient.On("StartService", "myapp").Return(nil)

	err := RollbackWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
}

func TestRollback_GetVersionError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("GetCurrentVersion").Return(0, errors.New("SSH failed"))

	err := RollbackWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get current version")
}

func TestRollback_CannotRollbackVersion0(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("GetCurrentVersion").Return(0, nil)

	err := RollbackWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot rollback: no previous version")
}

func TestRollback_CannotRollbackVersion1(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("GetCurrentVersion").Return(1, nil)

	err := RollbackWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot rollback: no previous version")
}

func TestRollback_UpdateManifestError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("GetCurrentVersion").Return(5, nil)
	mockClient.On("UpdateManifest", 4).Return(errors.New("permission denied"))

	err := RollbackWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to update compose.yaml")
}

func TestRollback_RestartError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("GetCurrentVersion").Return(5, nil)
	mockClient.On("UpdateManifest", 4).Return(nil)
	mockClient.On("StartService", "myapp").Return(errors.New("compose up failed"))

	err := RollbackWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to start service")
}

func TestRollback_VersionDecrement(t *testing.T) {
	tests := []struct {
		name            string
		currentVersion  int
		expectedVersion int
	}{
		{"version 2 to 1", 2, 1},
		{"version 10 to 9", 10, 9},
		{"version 100 to 99", 100, 99},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClient := new(MockDeployer)
			cfg := newTestConfig()

			mockClient.On("GetCurrentVersion").Return(tt.currentVersion, nil)
			mockClient.On("UpdateManifest", tt.expectedVersion).Return(nil)
			mockClient.On("StartService", "myapp").Return(nil)

			err := RollbackWithClient(cfg, mockClient, nil)

			require.NoError(t, err)
			mockClient.AssertCalled(t, "UpdateManifest", tt.expectedVersion)
		})
	}
}

func TestRollback_LockReleasedOnError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("GetCurrentVersion").Return(0, errors.New("connection failed"))

	err := RollbackWithClient(cfg, mockClient, nil)
	require.Error(t, err)

	unlock, err := acquireLock(cfg.StackPath())
	require.NoError(t, err, "lock should be released after rollback error")
	unlock()
}

func TestRollback_PrebuiltService(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:   "nginx",
		Server: "testserver",
		Stack:  "/stacks/nginx",
		Image:  "nginx:latest", // Pre-built image
	}

	// Mock should not be called for pre-built services
	err := RollbackWithClient(cfg, mockClient, &Options{Output: io.Discard})

	require.NoError(t, err)
	mockClient.AssertNotCalled(t, "GetCurrentVersion")
	mockClient.AssertNotCalled(t, "UpdateManifest")
	mockClient.AssertNotCalled(t, "StartService")
}

// Auto-create stack tests

func TestDeploy_AutoCreateStack_FirstDeploy(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	// Stack doesn't exist yet (no domain = no traefik_web)
	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"myapp"}).Return(nil)
	mockClient.On("CreateStack", mock.AnythingOfType("string")).Return(nil)
	mockClient.On("EnsureNetwork", "myapp_internal").Return(nil)

	// Normal deploy flow
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("UpdateManifest", 1).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
	mockClient.AssertCalled(t, "StackExists")
	mockClient.AssertCalled(t, "CreateEnvFiles", []string{"myapp"})
	mockClient.AssertCalled(t, "CreateStack", mock.AnythingOfType("string"))
	mockClient.AssertNotCalled(t, "EnsureNetwork", "traefik_web")
	mockClient.AssertCalled(t, "EnsureNetwork", "myapp_internal")
}

func TestDeploy_AutoCreateStack_SecondDeploySkipsCreation(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	// Stack already exists
	mockClient.On("StackExists").Return(true, nil)
	// CreateStack, EnsureNetwork, CreateEnvFile should NOT be called

	// Normal deploy flow
	mockClient.On("GetCurrentVersion").Return(1, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 2).Return(nil)
	mockClient.On("UpdateManifest", 2).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
	mockClient.AssertCalled(t, "StackExists")
	mockClient.AssertNotCalled(t, "CreateStack")
	mockClient.AssertNotCalled(t, "EnsureNetwork")
	mockClient.AssertNotCalled(t, "CreateEnvFiles")
}

func TestDeploy_AutoCreateStack_StackExistsCheckError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	// StackExists returns an error
	mockClient.On("StackExists").Return(false, errors.New("SSH connection failed"))

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to check stack existence")
	mockClient.AssertCalled(t, "StackExists")
	mockClient.AssertNotCalled(t, "CreateStack")
}

func TestDeploy_AutoCreateStack_CreateStackError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	// Stack doesn't exist, env files succeed, but creation fails
	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"myapp"}).Return(nil)
	mockClient.On("CreateStack", mock.AnythingOfType("string")).Return(errors.New("permission denied"))

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create stack")
	mockClient.AssertCalled(t, "CreateEnvFiles", []string{"myapp"})
	mockClient.AssertCalled(t, "CreateStack", mock.AnythingOfType("string"))
	mockClient.AssertNotCalled(t, "EnsureNetwork")
}

func TestDeploy_AutoCreateStack_EnsureNetworkError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		Domain:     "example.com",
	}

	// Env files and stack creation succeed, but traefik network creation fails
	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"web"}).Return(nil)
	mockClient.On("CreateStack", mock.AnythingOfType("string")).Return(nil)
	mockClient.On("EnsureNetwork", "traefik_web").Return(errors.New("network error"))

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to ensure network")
	mockClient.AssertCalled(t, "CreateEnvFiles", []string{"web"})
	mockClient.AssertCalled(t, "EnsureNetwork", "traefik_web")
}

func TestDeploy_AutoCreateStack_CreateEnvFilesError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	// Env file creation fails before CreateStack is reached
	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"myapp"}).Return(errors.New("permission denied"))

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create env files")
	mockClient.AssertCalled(t, "CreateEnvFiles", []string{"myapp"})
	mockClient.AssertNotCalled(t, "CreateStack")
	mockClient.AssertNotCalled(t, "EnsureNetwork")
}

func TestDeploy_AutoCreateStack_WithDomain(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		Domain:     "example.com",
	}

	// Stack creation with domain should still ensure traefik_web
	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"web"}).Return(nil)
	mockClient.On("CreateStack", mock.AnythingOfType("string")).Return(nil)
	mockClient.On("EnsureNetwork", "traefik_web").Return(nil)
	mockClient.On("EnsureNetwork", "myapp_internal").Return(nil)

	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("UpdateManifest", 1).Return(nil)
	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertCalled(t, "EnsureNetwork", "traefik_web")
	mockClient.AssertCalled(t, "EnsureNetwork", "myapp_internal")
}

// Pre-built image tests

func TestDeploy_PrebuiltService_PullsImage(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:   "nginx",
		Server: "testserver",
		Stack:  "/stacks/nginx",
		Image:  "nginx:latest", // Pre-built image
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("PullImage", "nginx:latest").Return(nil)
	mockClient.On("RolloutService", "nginx").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertCalled(t, "PullImage", "nginx:latest")
	mockClient.AssertNotCalled(t, "Rsync")
	mockClient.AssertNotCalled(t, "BuildImage")
	mockClient.AssertNotCalled(t, "UpdateManifest")
}

func TestDeploy_PrebuiltService_PullError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:   "nginx",
		Server: "testserver",
		Stack:  "/stacks/nginx",
		Image:  "nginx:latest",
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("PullImage", "nginx:latest").Return(errors.New("image not found"))
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to pull image")
	mockClient.AssertCalled(t, "PullImage", "nginx:latest")
	mockClient.AssertNotCalled(t, "BuildImage")
	mockClient.AssertNotCalled(t, "UpdateManifest")
}

func TestDeploy_BuiltService_BuildsImage(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "myapp",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		// No Image field - custom build
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("UpdateManifest", 1).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertCalled(t, "Rsync", mock.Anything, "/tmp/build")
	mockClient.AssertCalled(t, "BuildImage", "/tmp/build", 1)
	mockClient.AssertCalled(t, "UpdateManifest", 1)
	mockClient.AssertNotCalled(t, "PullImage")
}

// Dependency tests

func TestDeploy_StoppedDependenciesNeverStart(t *testing.T) {
	for _, tc := range []struct {
		name, rt, dep, image string
	}{
		{"prebuilt", "compose", "postgres", "postgres:16"},
		{"custom", "compose", "api", ""},
		{"k3s", "k3s", "db", "postgres:16"},
		{"unknown", "k3s", "backend", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{Name: "web", Stack: "/stacks/myapp", Context: ".",
				DependsOn: config.Dependencies{{Name: tc.dep}}}
			opts := &Options{Runtime: tc.rt}
			if tc.name != "unknown" {
				opts.Dependencies = map[string]*config.Config{tc.dep: {Name: tc.dep, Image: tc.image}}
			}
			client := new(MockDeployer)
			client.On("StackExists").Return(true, nil).Maybe()
			client.On("GetCurrentVersion").Return(1, nil).Maybe()
			client.On("IsServiceRunning", tc.dep).Return(false, nil).Once()
			client.On("PullImage", mock.Anything).Return(nil).Maybe()
			client.On("StartService", tc.dep).Return(errors.New("unexpected start")).Maybe()
			err := DeployWithClient(cfg, client, opts)
			require.ErrorContains(t, err, "dependency "+tc.dep+" is not running")
			client.AssertExpectations(t)
			for _, method := range []string{"StartService", "RolloutService", "PullImage", "MakeTempDir", "CreateStack", "CopyFiles"} {
				client.AssertNumberOfCalls(t, method, 0)
			}
		})
	}
}

func TestDeploy_DependencyRunning_NotRestarted(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		DependsOn:  config.Dependencies{{Name: "db"}},
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)

	// Dependency check: db already running
	mockClient.On("IsServiceRunning", "db").Return(true, nil)

	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("UpdateManifest", 1).Return(nil)
	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertCalled(t, "IsServiceRunning", "db")
	mockClient.AssertNotCalled(t, "StartService", "db")
}

func TestDeploy_TransitiveDependencyStopsBeforeMutation(t *testing.T) {
	cfg := &config.Config{Name: "web", Stack: "/stacks/myapp", Context: ".",
		DependsOn: config.Dependencies{{Name: "backend"}, {Name: "db"}}}
	opts := &Options{AllServices: map[string]*config.Config{
		"web":     cfg,
		"backend": {DependsOn: config.Dependencies{{Name: "db"}, {Name: "assets"}}},
		"db":      {Image: "postgres:16"}, "assets": {Image: "store:1"},
	}}
	client := new(MockDeployer)
	client.On("IsServiceRunning", "backend").Return(true, nil).Once()
	client.On("IsServiceRunning", "db").Return(true, nil).Once()
	client.On("IsServiceRunning", "assets").Return(false, nil).Once()
	err := DeployWithClient(cfg, client, opts)
	require.ErrorContains(t, err, "dependency assets is not running")
	client.AssertExpectations(t)
	client.AssertNumberOfCalls(t, "StackExists", 0)
}

func TestDeploy_DependencyCheckError_FailsDeployment(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		DependsOn:  config.Dependencies{{Name: "db"}},
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)

	// IsServiceRunning returns error
	mockClient.On("IsServiceRunning", "db").Return(false, errors.New("docker ps failed"))

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to check if dependency db is running")
	mockClient.AssertCalled(t, "IsServiceRunning", "db")
	mockClient.AssertNotCalled(t, "StartService", "db")
	mockClient.AssertNotCalled(t, "MakeTempDir")
}

func TestDeploy_NoDependencies_SkipsDependencyChecks(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		DependsOn:  nil, // No dependencies
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("UpdateManifest", 1).Return(nil)
	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertNotCalled(t, "IsServiceRunning")
	mockClient.AssertCalled(t, "RolloutService", "web") // Main service is rolled out
}

// Integration tests for comprehensive deploy scenarios

func TestDeploy_IntegrationFirstDeployCreatesEverything(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		Domain:     "example.com",
	}

	// First deploy: stack doesn't exist
	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"web"}).Return(nil)
	mockClient.On("CreateStack", mock.AnythingOfType("string")).Return(nil)
	mockClient.On("EnsureNetwork", "traefik_web").Return(nil)
	mockClient.On("EnsureNetwork", "myapp_internal").Return(nil)

	// Normal build and deploy
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("UpdateManifest", 1).Return(nil)
	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
	mockClient.AssertCalled(t, "StackExists")
	mockClient.AssertCalled(t, "CreateEnvFiles", []string{"web"})
	mockClient.AssertCalled(t, "CreateStack", mock.AnythingOfType("string"))
	mockClient.AssertCalled(t, "EnsureNetwork", "traefik_web")
	mockClient.AssertCalled(t, "EnsureNetwork", "myapp_internal")
}

func TestDeploy_IntegrationSecondDeploySkipsCreation(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
	}

	// Second deploy: stack already exists
	mockClient.On("StackExists").Return(true, nil)

	// Only normal deployment steps, no creation steps
	mockClient.On("GetCurrentVersion").Return(1, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 2).Return(nil)
	mockClient.On("UpdateManifest", 2).Return(nil)
	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
	mockClient.AssertCalled(t, "StackExists")
	mockClient.AssertNotCalled(t, "CreateStack")
	mockClient.AssertNotCalled(t, "EnsureNetwork")
	mockClient.AssertNotCalled(t, "CreateEnvFiles")
}

func TestDeploy_IntegrationWithRunningDependency(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		DependsOn:  config.Dependencies{{Name: "db"}, {Name: "redis"}},
	}

	dbCfg := &config.Config{
		Name:   "db",
		Server: "testserver",
		Stack:  "/stacks/myapp",
		Image:  "postgres:16",
	}

	redisCfg := &config.Config{
		Name:   "redis",
		Server: "testserver",
		Stack:  "/stacks/myapp",
		Image:  "redis:7",
	}

	opts := &Options{
		Dependencies: map[string]*config.Config{
			"db":    dbCfg,
			"redis": redisCfg,
		},
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)

	// Both already running
	mockClient.On("IsServiceRunning", "db").Return(true, nil)
	mockClient.On("IsServiceRunning", "redis").Return(true, nil)

	// Neither should be started or pulled
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("UpdateManifest", 1).Return(nil)
	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, opts)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
	mockClient.AssertCalled(t, "IsServiceRunning", "db")
	mockClient.AssertCalled(t, "IsServiceRunning", "redis")
	mockClient.AssertNotCalled(t, "PullImage", "postgres:16")
	mockClient.AssertNotCalled(t, "StartService", "db")
	mockClient.AssertNotCalled(t, "PullImage", "redis:7")
	mockClient.AssertNotCalled(t, "StartService", "redis")
}

func TestDeploy_IntegrationPrebuiltServicePullsInsteadOfBuilds(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:   "nginx",
		Server: "testserver",
		Stack:  "/stacks/nginx",
		Image:  "nginx:alpine",
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("PullImage", "nginx:alpine").Return(nil)
	mockClient.On("RolloutService", "nginx").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
	mockClient.AssertCalled(t, "PullImage", "nginx:alpine")
	mockClient.AssertNotCalled(t, "Rsync")
	mockClient.AssertNotCalled(t, "BuildImage")
	mockClient.AssertNotCalled(t, "UpdateManifest")
}
