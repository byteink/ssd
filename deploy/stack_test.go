package deploy

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/byteink/ssd/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestDeploy_AutoCreateStack_EnvFilesCreatedBeforeCreateStack(t *testing.T) {
	// Env files must be created BEFORE CreateStack, because docker compose config
	// validates that referenced env_file paths exist on disk.
	var callOrder []string

	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "api",
		Server:     "testserver",
		Stack:      "/stacks/myproject",
		Dockerfile: "./Dockerfile",
		Context:    "./api",
		DependsOn:  config.Dependencies{{Name: "postgres"}},
	}

	postgresCfg := &config.Config{
		Name:   "postgres",
		Server: "testserver",
		Stack:  "/stacks/myproject",
		Image:  "postgres:16",
	}

	opts := &Options{
		Dependencies: map[string]*config.Config{
			"postgres": postgresCfg,
		},
		AllServices: map[string]*config.Config{
			"api":      cfg,
			"postgres": postgresCfg,
		},
	}

	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		callOrder = append(callOrder, "CreateEnvFiles")
	})
	mockClient.On("CreateStack", mock.AnythingOfType("string")).Return(nil).Run(func(args mock.Arguments) {
		callOrder = append(callOrder, "CreateStack")
	})
	mockClient.On("EnsureNetwork", mock.Anything).Return(nil)

	// Normal deploy flow (AllServices triggers regeneration instead of UpdateManifest)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("IsServiceRunning", "postgres").Return(true, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("ReadManifest").Return(manifestFixture(t, cfg, opts, nil), nil)
	mockClient.On("RolloutService", "api").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, opts)
	require.NoError(t, err)

	// CreateEnvFiles must come before CreateStack in the initial phase
	envFilesIdx := -1
	createStackIdx := -1
	for i, call := range callOrder {
		if call == "CreateEnvFiles" && envFilesIdx == -1 {
			envFilesIdx = i
		}
		if call == "CreateStack" && createStackIdx == -1 {
			createStackIdx = i
		}
	}
	require.NotEqual(t, -1, envFilesIdx, "CreateEnvFiles should have been called")
	require.NotEqual(t, -1, createStackIdx, "CreateStack should have been called")
	assert.Less(t, envFilesIdx, createStackIdx,
		"CreateEnvFiles must be called before CreateStack")
}

func TestDeploy_AutoCreateStack_UsesAllServices(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "api",
		Server:     "testserver",
		Stack:      "/stacks/myproject",
		Dockerfile: "./Dockerfile",
		Context:    "./api",
		DependsOn:  config.Dependencies{{Name: "postgres"}},
	}

	postgresCfg := &config.Config{
		Name:   "postgres",
		Server: "testserver",
		Stack:  "/stacks/myproject",
		Image:  "postgres:16",
	}

	opts := &Options{
		Dependencies: map[string]*config.Config{
			"postgres": postgresCfg,
		},
		AllServices: map[string]*config.Config{
			"api":      cfg,
			"postgres": postgresCfg,
		},
	}

	// Stack doesn't exist - should create with ALL services
	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"api", "postgres"}).Return(nil)
	mockClient.On("CreateStack", mock.MatchedBy(func(content string) bool {
		// Compose must contain both api AND postgres services
		return strings.Contains(content, "api:") && strings.Contains(content, "postgres:")
	})).Return(nil)
	mockClient.On("EnsureNetwork", "myproject_internal").Return(nil)

	// Normal deploy flow for api
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("IsServiceRunning", "postgres").Return(true, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	// AllServices triggers compose regeneration instead of UpdateManifest
	mockClient.On("ReadManifest").Return(manifestFixture(t, cfg, opts, nil), nil)
	mockClient.On("RolloutService", "api").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, opts)

	require.NoError(t, err)
	// Verify env files created for ALL services via batch call
	mockClient.AssertCalled(t, "CreateEnvFiles", []string{"api", "postgres"})
	mockClient.AssertNotCalled(t, "UpdateManifest")
}

func TestDeploy_AutoCreateStack_FallsBackToSingleService(t *testing.T) {
	// When AllServices is not provided, should still work with just the current service
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"myapp"}).Return(nil)
	mockClient.On("CreateStack", mock.AnythingOfType("string")).Return(nil)
	mockClient.On("EnsureNetwork", "myapp_internal").Return(nil)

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
	mockClient.AssertCalled(t, "CreateEnvFiles", []string{"myapp"})
}

func TestDeploy_BuildOnly_SkipsStartAndDeps(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "api",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		DependsOn:  config.Dependencies{{Name: "postgres"}},
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(2, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 3).Return(nil)
	mockClient.On("UpdateManifest", 3).Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	opts := &Options{BuildOnly: true}
	err := DeployWithClient(cfg, mockClient, opts)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
	// BuildOnly must NOT start the service or check dependencies
	mockClient.AssertNotCalled(t, "StartService")
	mockClient.AssertNotCalled(t, "IsServiceRunning")
}

func TestDeploy_BuildOnly_PrebuiltPullsButDoesNotStart(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:   "redis",
		Server: "testserver",
		Stack:  "/stacks/myapp",
		Image:  "redis:7",
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("PullImage", "redis:7").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	opts := &Options{BuildOnly: true}
	err := DeployWithClient(cfg, mockClient, opts)

	require.NoError(t, err)
	mockClient.AssertCalled(t, "PullImage", "redis:7")
	mockClient.AssertNotCalled(t, "StartService")
}

func TestDeploy_IntegrationSingleServiceOnlyTargetRestarted(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "api",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    "./api",
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(5, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 6).Return(nil)
	mockClient.On("UpdateManifest", 6).Return(nil)
	mockClient.On("RolloutService", "api").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
	mockClient.AssertCalled(t, "RolloutService", "api")
	mockClient.AssertNotCalled(t, "RestartStack")
}

func TestDeploy_RegeneratesComposeWithAllServices(t *testing.T) {
	// When AllServices is provided, deploy should regenerate compose.yaml
	// from config instead of regex-replacing the image tag. This ensures
	// config changes (ports, labels, etc.) are always reflected.
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		Domain:     "example.com",
		Port:       3000,
	}

	dbCfg := &config.Config{
		Name:   "db",
		Server: "testserver",
		Stack:  "/stacks/myapp",
		Image:  "postgres:16",
	}

	opts := &Options{
		AllServices: map[string]*config.Config{
			"web": cfg,
			"db":  dbCfg,
		},
	}

	// Existing stack with version 2 for web
	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(2, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 3).Return(nil)

	// Regeneration: reads existing compose, generates new, writes
	mockClient.On("ReadManifest").Return("services:\n  web:\n    image: ssd-myapp-web:2\n  db:\n    image: postgres:16\n", nil)
	mockClient.On("CreateEnvFiles", mock.Anything).Return(nil)
	mockClient.On("CreateStack", mock.MatchedBy(func(content string) bool {
		return strings.Contains(content, "web:") &&
			strings.Contains(content, "db:") &&
			strings.Contains(content, "ssd-myapp-web:3") &&
			strings.Contains(content, "3000")
	})).Return(nil)

	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, opts)

	require.NoError(t, err)
	mockClient.AssertCalled(t, "ReadManifest")
	mockClient.AssertCalled(t, "CreateStack", mock.Anything)
	mockClient.AssertNotCalled(t, "UpdateManifest")
}

func TestDeploy_RegeneratesCompose_PreservesOtherVersions(t *testing.T) {
	// When regenerating compose, versions of other services must be
	// preserved from the existing compose.yaml, not reset to 0.
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "api",
		Server:     "testserver",
		Stack:      "/stacks/myproject",
		Dockerfile: "./Dockerfile",
		Context:    "./api",
	}

	webCfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myproject",
		Dockerfile: "./Dockerfile",
		Context:    "./web",
	}

	opts := &Options{
		AllServices: map[string]*config.Config{
			"api": cfg,
			"web": webCfg,
		},
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(5, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 6).Return(nil)

	// Existing compose has web at version 10
	mockClient.On("ReadManifest").Return("services:\n  api:\n    image: ssd-myproject-api:5\n  web:\n    image: ssd-myproject-web:10\n", nil)
	mockClient.On("CreateEnvFiles", mock.Anything).Return(nil)
	mockClient.On("CreateStack", mock.MatchedBy(func(content string) bool {
		// api bumped to 6, web stays at 10
		return strings.Contains(content, "ssd-myproject-api:6") &&
			strings.Contains(content, "ssd-myproject-web:10")
	})).Return(nil)

	mockClient.On("RolloutService", "api").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, opts)

	require.NoError(t, err)
	mockClient.AssertCalled(t, "CreateStack", mock.Anything)
}

// K3s runtime tests

func newK3sTestConfig() *config.Config {
	return &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
	}
}

func TestDeploy_K3s_Success(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newK3sTestConfig()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(2, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 3).Return(nil)
	mockClient.On("UpdateManifest", 3).Return(nil)
	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, &Options{Runtime: "k3s"})

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
}

func TestDeploy_K3s_FirstDeploy_GeneratesManifests(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newK3sTestConfig()
	cfg.Port = 3000
	cfg.Domain = "example.com"

	opts := &Options{
		Runtime: "k3s",
		AllServices: map[string]*config.Config{
			"web": cfg,
		},
	}

	// First deploy — stack doesn't exist
	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"web"}).Return(nil)
	mockClient.On("CreateStack", mock.MatchedBy(func(content string) bool {
		// Must contain K8s manifests, not Docker Compose
		return strings.Contains(content, "apiVersion:") &&
			strings.Contains(content, "kind: Deployment") &&
			strings.Contains(content, "kind: Service") &&
			strings.Contains(content, "kind: Ingress")
	})).Return(nil)

	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("ReadManifest").Return(manifestFixture(t, cfg, opts, nil), nil)
	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, opts)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
	// K3s must NOT create docker networks
	mockClient.AssertNotCalled(t, "EnsureNetwork", "traefik_web")
	mockClient.AssertNotCalled(t, "EnsureNetwork", mock.Anything)
}

func TestDeploy_K3s_FirstDeploy_NoDomain_NoIngress(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newK3sTestConfig()
	cfg.Port = 3000
	cfg.Domain = "" // No domain

	opts := &Options{
		Runtime: "k3s",
		AllServices: map[string]*config.Config{
			"web": cfg,
		},
	}

	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"web"}).Return(nil)
	mockClient.On("CreateStack", mock.MatchedBy(func(content string) bool {
		return strings.Contains(content, "kind: Deployment") &&
			!strings.Contains(content, "kind: Ingress")
	})).Return(nil)

	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("ReadManifest").Return(manifestFixture(t, cfg, opts, nil), nil)
	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, opts)

	require.NoError(t, err)
	mockClient.AssertNotCalled(t, "EnsureNetwork", mock.Anything)
}

func TestDeploy_K3s_RegeneratesManifests_PreservesVersions(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "api",
		Server:     "testserver",
		Stack:      "/stacks/myproject",
		Dockerfile: "./Dockerfile",
		Context:    "./api",
		Port:       8080,
	}

	webCfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myproject",
		Dockerfile: "./Dockerfile",
		Context:    "./web",
		Port:       3000,
	}

	opts := &Options{
		Runtime: "k3s",
		AllServices: map[string]*config.Config{
			"api": cfg,
			"web": webCfg,
		},
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(5, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 6).Return(nil)

	// Existing manifests have web at version 10
	mockClient.On("ReadManifest").Return(manifestFixture(t, cfg, opts, map[string]int{"api": 5, "web": 10}), nil)
	mockClient.On("CreateEnvFiles", mock.Anything).Return(nil)
	mockClient.On("CreateStack", mock.MatchedBy(func(content string) bool {
		// api bumped to 6, web stays at 10; must be K8s manifests
		return strings.Contains(content, "ssd-myproject-api:6") &&
			strings.Contains(content, "ssd-myproject-web:10") &&
			strings.Contains(content, "kind: Deployment")
	})).Return(nil)

	mockClient.On("RolloutService", "api").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, opts)

	require.NoError(t, err)
	mockClient.AssertCalled(t, "CreateStack", mock.Anything)
	mockClient.AssertNotCalled(t, "UpdateManifest")
}

func TestDeploy_K3s_MultiService(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:       "web",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		Port:       3000,
		Domain:     "example.com",
	}

	dbCfg := &config.Config{
		Name:   "db",
		Server: "testserver",
		Stack:  "/stacks/myapp",
		Image:  "postgres:16",
		Port:   5432,
	}

	opts := &Options{
		Runtime: "k3s",
		AllServices: map[string]*config.Config{
			"web": cfg,
			"db":  dbCfg,
		},
	}

	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"db", "web"}).Return(nil)
	mockClient.On("CreateStack", mock.MatchedBy(func(content string) bool {
		// Must contain both services as K8s resources
		return strings.Contains(content, "kind: Deployment") &&
			strings.Contains(content, "app: web") &&
			strings.Contains(content, "app: db")
	})).Return(nil)

	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("ReadManifest").Return(manifestFixture(t, cfg, opts, nil), nil)
	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, opts)

	require.NoError(t, err)
	mockClient.AssertNotCalled(t, "EnsureNetwork", mock.Anything)
}

func TestDeploy_K3s_BuildOnly(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newK3sTestConfig()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(2, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 3).Return(nil)
	mockClient.On("UpdateManifest", 3).Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	opts := &Options{Runtime: "k3s", BuildOnly: true}
	err := DeployWithClient(cfg, mockClient, opts)

	require.NoError(t, err)
	mockClient.AssertNotCalled(t, "StartService")
	mockClient.AssertNotCalled(t, "RolloutService")
}

func TestDeploy_K3s_PrebuiltImage(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:   "nginx",
		Server: "testserver",
		Stack:  "/stacks/myapp",
		Image:  "nginx:latest",
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("PullImage", "nginx:latest").Return(nil)
	mockClient.On("RolloutService", "nginx").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, &Options{Runtime: "k3s"})

	require.NoError(t, err)
	mockClient.AssertCalled(t, "PullImage", "nginx:latest")
	mockClient.AssertNotCalled(t, "BuildImage")
}

func TestDeploy_K3s_RecreateStrategy(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newK3sTestConfig()
	cfg.Deploy = &config.DeployConfig{Strategy: "recreate"}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(1, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 2).Return(nil)
	mockClient.On("UpdateManifest", 2).Return(nil)
	mockClient.On("StartService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, &Options{Runtime: "k3s"})

	require.NoError(t, err)
	mockClient.AssertCalled(t, "StartService", "web")
	mockClient.AssertNotCalled(t, "RolloutService")
}

// K3s rollback tests

func TestRollback_K3s_Success(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newK3sTestConfig()

	mockClient.On("GetCurrentVersion").Return(5, nil)
	mockClient.On("UpdateManifest", 4).Return(nil)
	mockClient.On("StartService", "web").Return(nil)

	err := RollbackWithClient(cfg, mockClient, &Options{Runtime: "k3s"})

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
}

func TestRollback_K3s_CannotRollbackVersion1(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newK3sTestConfig()

	mockClient.On("GetCurrentVersion").Return(1, nil)

	err := RollbackWithClient(cfg, mockClient, &Options{Runtime: "k3s"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot rollback: no previous version")
}

func TestRollback_K3s_PrebuiltSkipped(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := &config.Config{
		Name:   "nginx",
		Server: "testserver",
		Stack:  "/stacks/myapp",
		Image:  "nginx:latest",
	}

	err := RollbackWithClient(cfg, mockClient, &Options{Runtime: "k3s", Output: io.Discard})

	require.NoError(t, err)
	mockClient.AssertNotCalled(t, "GetCurrentVersion")
}

// Verify compose runtime unchanged — networks still created (default runtime)
// Covered by TestDeploy_AutoCreateStack_WithDomain above.

func TestDeploy_K3s_CreateStackError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newK3sTestConfig()
	cfg.Port = 3000

	opts := &Options{
		Runtime: "k3s",
		AllServices: map[string]*config.Config{
			"web": cfg,
		},
	}

	// Stack doesn't exist — triggers manifest generation
	mockClient.On("StackExists").Return(false, nil)
	mockClient.On("CreateEnvFiles", []string{"web"}).Return(nil)
	mockClient.On("CreateStack", mock.AnythingOfType("string")).Return(errors.New("manifest validation failed"))

	err := DeployWithClient(cfg, mockClient, opts)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create stack")
	assert.Contains(t, err.Error(), "manifest validation failed")
}

func TestDeploy_K3s_CopyFiles(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newK3sTestConfig()
	cfg.Files = map[string]string{
		"./config.yaml": "/app/config.yaml",
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("CopyFiles", cfg.Files).Return(nil)
	mockClient.On("GetCurrentVersion").Return(1, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 2).Return(nil)
	mockClient.On("UpdateManifest", 2).Return(nil)
	mockClient.On("RolloutService", "web").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, &Options{Runtime: "k3s"})

	require.NoError(t, err)
	mockClient.AssertCalled(t, "CopyFiles", cfg.Files)
}

func TestDeploy_EnvFile_UploadsBeforeStart(t *testing.T) {
	tmp := t.TempDir()
	envPath := filepath.Join(tmp, ".env")
	require.NoError(t, os.WriteFile(envPath, []byte("FOO=bar\n"), 0600))

	mockClient := new(MockDeployer)
	cfg := newTestConfig()
	cfg.EnvFile = envPath

	order := []string{}
	record := func(name string) func(mock.Arguments) {
		return func(mock.Arguments) { order = append(order, name) }
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(4, nil)
	mockClient.On("MakeTempDir").Return("/tmp/b", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/b").Return(nil)
	mockClient.On("BuildImage", "/tmp/b", 5).Return(nil)
	mockClient.On("UpdateManifest", 5).Return(nil)
	mockClient.On("UploadEnvFile", "myapp", envPath).Return(nil).Run(record("upload"))
	mockClient.On("RolloutService", "myapp").Return(nil).Run(record("rollout"))
	mockClient.On("Cleanup", "/tmp/b").Return(nil)

	require.NoError(t, DeployWithClient(cfg, mockClient, nil))
	mockClient.AssertExpectations(t)
	require.Equal(t, []string{"upload", "rollout"}, order, "env_file must upload before service start")
}

func TestDeploy_EnvFile_NotSet_NoUpload(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(4, nil)
	mockClient.On("MakeTempDir").Return("/tmp/b", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/b").Return(nil)
	mockClient.On("BuildImage", "/tmp/b", 5).Return(nil)
	mockClient.On("UpdateManifest", 5).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/b").Return(nil)

	require.NoError(t, DeployWithClient(cfg, mockClient, nil))
	mockClient.AssertNotCalled(t, "UploadEnvFile", mock.Anything, mock.Anything)
}
