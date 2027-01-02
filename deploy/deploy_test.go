package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/byteink/ssd/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// MockDeployer is a mock implementation of the Deployer interface
type MockDeployer struct {
	mock.Mock

	buildArgsMu  sync.Mutex
	buildArgs    map[string]string
	buildSecrets map[string]string
}

// LastBuildSecrets returns the build secrets passed to the most recent
// BuildImage call.
func (m *MockDeployer) LastBuildSecrets() map[string]string {
	m.buildArgsMu.Lock()
	defer m.buildArgsMu.Unlock()
	return m.buildSecrets
}

// LastBuildArgs returns the build args passed to the most recent BuildImage call.
func (m *MockDeployer) LastBuildArgs() map[string]string {
	m.buildArgsMu.Lock()
	defer m.buildArgsMu.Unlock()
	return m.buildArgs
}

func (m *MockDeployer) GetCurrentVersion(ctx context.Context) (int, error) {
	args := m.Called()
	return args.Int(0), args.Error(1)
}

func (m *MockDeployer) ReadManifest(ctx context.Context) (string, error) {
	args := m.Called()
	return args.String(0), args.Error(1)
}

func (m *MockDeployer) MakeTempDir(ctx context.Context) (string, error) {
	args := m.Called()
	return args.String(0), args.Error(1)
}

func (m *MockDeployer) Rsync(ctx context.Context, localPath, remotePath string) error {
	args := m.Called(localPath, remotePath)
	return args.Error(0)
}

// buildArgs are recorded rather than matched, so the existing
// On("BuildImage", dir, version) expectations stay valid; assert on
// LastBuildArgs().
func (m *MockDeployer) BuildImage(ctx context.Context, buildDir string, version int, buildArgs, buildSecrets map[string]string) error {
	m.buildArgsMu.Lock()
	m.buildArgs = buildArgs
	m.buildSecrets = buildSecrets
	m.buildArgsMu.Unlock()
	args := m.Called(buildDir, version)
	return args.Error(0)
}

func (m *MockDeployer) UpdateManifest(ctx context.Context, version int) error {
	args := m.Called(version)
	return args.Error(0)
}

func (m *MockDeployer) RestartStack(ctx context.Context) error {
	args := m.Called()
	return args.Error(0)
}

func (m *MockDeployer) Cleanup(ctx context.Context, path string) error {
	args := m.Called(path)
	return args.Error(0)
}

func (m *MockDeployer) StackExists(ctx context.Context) (bool, error) {
	args := m.Called()
	return args.Bool(0), args.Error(1)
}

func (m *MockDeployer) CreateStack(ctx context.Context, composeContent string) error {
	args := m.Called(composeContent)
	return args.Error(0)
}

func (m *MockDeployer) EnsureNetwork(ctx context.Context, name string) error {
	args := m.Called(name)
	return args.Error(0)
}

func (m *MockDeployer) CreateEnvFiles(ctx context.Context, serviceNames []string) error {
	args := m.Called(serviceNames)
	return args.Error(0)
}

func (m *MockDeployer) UploadEnvFile(ctx context.Context, serviceName, localPath string) error {
	args := m.Called(serviceName, localPath)
	return args.Error(0)
}

func (m *MockDeployer) GetEnvFile(ctx context.Context, serviceName string) (string, error) {
	args := m.Called(serviceName)
	return args.String(0), args.Error(1)
}

func (m *MockDeployer) IsServiceRunning(ctx context.Context, serviceName string) (bool, error) {
	args := m.Called(serviceName)
	return args.Bool(0), args.Error(1)
}

func (m *MockDeployer) PullImage(ctx context.Context, image string) error {
	args := m.Called(image)
	return args.Error(0)
}

func (m *MockDeployer) StartService(ctx context.Context, serviceName string) error {
	args := m.Called(serviceName)
	return args.Error(0)
}

func (m *MockDeployer) RolloutService(ctx context.Context, serviceName string) error {
	args := m.Called(serviceName)
	return args.Error(0)
}

// SetOutput is a no-op for tests — they don't exercise streamed subprocess output.
func (m *MockDeployer) SetOutput(stdout, stderr io.Writer) {
	_, _ = stdout, stderr
}

func (m *MockDeployer) CopyFiles(ctx context.Context, files map[string]string) error {
	args := m.Called(files)
	return args.Error(0)
}

func newTestConfig() *config.Config {
	return &config.Config{
		Name:       "myapp",
		Server:     "testserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
	}
}

func TestDeploy_Success(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	// Setup expectations in order
	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(4, nil)
	mockClient.On("MakeTempDir").Return("/tmp/ssd-build-123", nil)
	mockClient.On("Rsync", mock.AnythingOfType("string"), "/tmp/ssd-build-123").Return(nil)
	mockClient.On("BuildImage", "/tmp/ssd-build-123", 5).Return(nil)
	mockClient.On("UpdateManifest", 5).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/ssd-build-123").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
}

func TestDeploy_FirstDeploy(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	// First deploy - version starts at 0
	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil) // Version 1
	mockClient.On("UpdateManifest", 1).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
}

func TestDeploy_GetVersionError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, errors.New("SSH connection failed"))

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get current version")
	assert.Contains(t, err.Error(), "SSH connection failed")
}

func TestDeploy_MakeTempDirError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(1, nil)
	mockClient.On("MakeTempDir").Return("", errors.New("disk full"))

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create temp directory")
	assert.Contains(t, err.Error(), "disk full")
}

func TestDeploy_RsyncError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(1, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(errors.New("connection reset"))
	mockClient.On("Cleanup", "/tmp/build").Return(nil) // Cleanup still called in defer

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to sync code")
	mockClient.AssertCalled(t, "Cleanup", "/tmp/build") // Verify cleanup was called
}

func TestDeploy_BuildError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(1, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 2).Return(errors.New("docker build failed"))
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to build image")
	mockClient.AssertCalled(t, "Cleanup", "/tmp/build")
}

func TestDeploy_UpdateManifestError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(1, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 2).Return(nil)
	mockClient.On("UpdateManifest", 2).Return(errors.New("permission denied"))
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to update compose.yaml")
	mockClient.AssertCalled(t, "Cleanup", "/tmp/build")
}

func TestDeploy_RestartError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(1, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 2).Return(nil)
	mockClient.On("UpdateManifest", 2).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(errors.New("compose up failed"))
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to rollout service")
	mockClient.AssertCalled(t, "Cleanup", "/tmp/build")
}

func TestDeploy_CleanupCalledEvenOnSuccess(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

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
	mockClient.AssertCalled(t, "Cleanup", "/tmp/build")
}

func TestDeploy_VersionIncrement(t *testing.T) {
	tests := []struct {
		name            string
		currentVersion  int
		expectedVersion int
	}{
		{"first deploy", 0, 1},
		{"second deploy", 1, 2},
		{"large version", 99, 100},
		{"triple digits", 999, 1000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClient := new(MockDeployer)
			cfg := newTestConfig()

			mockClient.On("StackExists").Return(true, nil)
			mockClient.On("GetCurrentVersion").Return(tt.currentVersion, nil)
			mockClient.On("MakeTempDir").Return("/tmp/build", nil)
			mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
			mockClient.On("BuildImage", "/tmp/build", tt.expectedVersion).Return(nil)
			mockClient.On("UpdateManifest", tt.expectedVersion).Return(nil)
			mockClient.On("RolloutService", "myapp").Return(nil)
			mockClient.On("Cleanup", "/tmp/build").Return(nil)

			err := DeployWithClient(cfg, mockClient, nil)

			require.NoError(t, err)
			mockClient.AssertCalled(t, "BuildImage", "/tmp/build", tt.expectedVersion)
			mockClient.AssertCalled(t, "UpdateManifest", tt.expectedVersion)
		})
	}
}

// --- image tag cleanup hook ---

// fakeTagCleaner records PruneOldTags invocations from the deploy hook.
// Matches the cleanup.ImageCleaner surface without importing the real
// cleanup package here — keeps the test decoupled and the mock tiny.
type fakeTagCleaner struct {
	calls []fakeTagCleanerCall
	err   error
}

type fakeTagCleanerCall struct {
	image   string
	keep    int
	running int
}

func (f *fakeTagCleaner) PruneOldTags(_ context.Context, image string, keep, running int) error {
	f.calls = append(f.calls, fakeTagCleanerCall{image, keep, running})
	return f.err
}

func TestDeploy_InvokesTagCleanupAfterRollout(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()
	keep := 2
	cfg.Cleanup = &config.CleanupConfig{Retention: &keep}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(4, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 5).Return(nil)
	mockClient.On("UpdateManifest", 5).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	tagCleaner := &fakeTagCleaner{}
	err := DeployWithClient(cfg, mockClient, &Options{TagCleaner: tagCleaner})

	require.NoError(t, err)
	require.Len(t, tagCleaner.calls, 1)
	assert.Equal(t, fakeTagCleanerCall{image: cfg.ImageName(), keep: 2, running: 5}, tagCleaner.calls[0])
}

func TestDeploy_TagCleanupDisabledWhenRetentionZero(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()
	keep := 0
	cfg.Cleanup = &config.CleanupConfig{Retention: &keep}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(4, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 5).Return(nil)
	mockClient.On("UpdateManifest", 5).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	tagCleaner := &fakeTagCleaner{}
	err := DeployWithClient(cfg, mockClient, &Options{TagCleaner: tagCleaner})

	require.NoError(t, err)
	assert.Empty(t, tagCleaner.calls, "retention=0 must disable tag cleanup")
}

func TestDeploy_TagCleanupErrorIsWarnOnly(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()
	// default retention=2 via RetainTags()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(4, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 5).Return(nil)
	mockClient.On("UpdateManifest", 5).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	tagCleaner := &fakeTagCleaner{err: errors.New("ssh down")}
	err := DeployWithClient(cfg, mockClient, &Options{TagCleaner: tagCleaner})

	require.NoError(t, err, "tag cleanup failures must not fail the deploy")
	require.Len(t, tagCleaner.calls, 1)
}

func TestDeploy_TagCleanupSkippedForPrebuiltImage(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()
	cfg.Image = "nginx:latest" // pre-built; ssd doesn't manage tags

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("PullImage", "nginx:latest").Return(nil)
	mockClient.On("UpdateManifest", mock.Anything).Maybe().Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	tagCleaner := &fakeTagCleaner{}
	err := DeployWithClient(cfg, mockClient, &Options{TagCleaner: tagCleaner})

	require.NoError(t, err)
	assert.Empty(t, tagCleaner.calls, "pre-built images have no ssd-managed tags to prune")
}

func TestDeploy_CleanupErrorIgnored(t *testing.T) {
	// Cleanup errors should not fail the deployment
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 1).Return(nil)
	mockClient.On("UpdateManifest", 1).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(errors.New("cleanup failed")) // Error here

	err := DeployWithClient(cfg, mockClient, nil)

	// Deployment should still succeed even if cleanup fails
	require.NoError(t, err)
}

func TestDeploy_UsesCorrectTempDir(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	customTempDir := "/var/tmp/ssd-custom-abc123"

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, nil)
	mockClient.On("MakeTempDir").Return(customTempDir, nil)
	mockClient.On("Rsync", mock.Anything, customTempDir).Return(nil) // Must use custom dir
	mockClient.On("BuildImage", customTempDir, 1).Return(nil)        // Must use custom dir
	mockClient.On("UpdateManifest", 1).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", customTempDir).Return(nil) // Must clean up custom dir

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertExpectations(t)
}

func TestAcquireLock_Success(t *testing.T) {
	stackPath := "/stacks/test-app"
	unlock, err := acquireLock(stackPath)
	require.NoError(t, err)
	require.NotNil(t, unlock)

	unlock()
}

func TestAcquireLock_SamePathTwice(t *testing.T) {
	stackPath := "/stacks/test-concurrent"

	unlock1, err := acquireLockWithTimeout(stackPath, 2*time.Second)
	require.NoError(t, err)
	defer unlock1()

	done := make(chan error, 1)
	go func() {
		_, err := acquireLockWithTimeout(stackPath, 500*time.Millisecond)
		done <- err
	}()

	select {
	case err := <-done:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "timeout waiting for deployment lock")
	case <-time.After(2 * time.Second):
		t.Fatal("expected timeout error but goroutine did not complete")
	}
}

func TestAcquireLock_ConcurrentDeploys(t *testing.T) {
	stackPath := "/stacks/concurrent-test"

	var wg sync.WaitGroup
	results := make(chan error, 2)
	ready := make(chan struct{})

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()

			<-ready

			unlock, err := acquireLockWithTimeout(stackPath, 300*time.Millisecond)
			if err != nil {
				results <- fmt.Errorf("goroutine %d: %w", id, err)
				return
			}

			time.Sleep(400 * time.Millisecond)
			unlock()
			results <- nil
		}(i)
	}

	time.Sleep(10 * time.Millisecond)
	close(ready)

	wg.Wait()
	close(results)

	successCount := 0
	timeoutCount := 0

	for err := range results {
		if err == nil {
			successCount++
		} else if err != nil && err.Error() != "" {
			timeoutCount++
		}
	}

	assert.Equal(t, 1, successCount, "exactly one deployment should succeed")
	assert.Equal(t, 1, timeoutCount, "exactly one deployment should timeout")
}

func TestAcquireLock_DifferentPaths(t *testing.T) {
	unlock1, err := acquireLock("/stacks/app1")
	require.NoError(t, err)
	defer unlock1()

	unlock2, err := acquireLock("/stacks/app2")
	require.NoError(t, err)
	defer unlock2()
}

func TestAcquireLock_UnlockReleases(t *testing.T) {
	stackPath := "/stacks/unlock-test"

	unlock1, err := acquireLock(stackPath)
	require.NoError(t, err)
	unlock1()

	unlock2, err := acquireLock(stackPath)
	require.NoError(t, err)
	defer unlock2()
}

func TestAcquireLock_LockFileCreated(t *testing.T) {
	stackPath := "/stacks/lockfile-test"
	unlock, err := acquireLock(stackPath)
	require.NoError(t, err)
	defer unlock()

	expectedPath := filepath.Join(os.TempDir(), "ssd-lock-")
	files, err := filepath.Glob(expectedPath + "*")
	require.NoError(t, err)
	assert.NotEmpty(t, files, "lock file should exist")
}

func TestDeploy_WithLocking(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StackExists").Return(true, nil)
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
}

func TestDeploy_LockReleasedOnError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(0, errors.New("connection failed"))

	err := DeployWithClient(cfg, mockClient, nil)
	require.Error(t, err)

	unlock, err := acquireLock(cfg.StackPath())
	require.NoError(t, err, "lock should be released after deployment error")
	unlock()
}

func TestAcquireLock_InvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(path, nil, 0600))
	t.Setenv("TMPDIR", path)
	unlock, err := acquireLock("/stacks/test")
	require.ErrorIs(t, err, unix.ENOTDIR)
	require.Nil(t, unlock)
}

func TestAcquireLock_FlockBehavior(t *testing.T) {
	lockPath := filepath.Join(os.TempDir(), "ssd-test-flock")
	t.Cleanup(func() {
		if err := os.Remove(lockPath); err != nil && !os.IsNotExist(err) {
			t.Logf("failed to remove lock file: %v", err)
		}
	})

	f1, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := f1.Close(); err != nil {
			t.Logf("failed to close f1: %v", err)
		}
	})

	err = unix.Flock(int(f1.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	require.NoError(t, err)

	f2, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := f2.Close(); err != nil {
			t.Logf("failed to close f2: %v", err)
		}
	})

	err = unix.Flock(int(f2.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	assert.Equal(t, unix.EWOULDBLOCK, err)

	err = unix.Flock(int(f1.Fd()), unix.LOCK_UN)
	require.NoError(t, err)

	err = unix.Flock(int(f2.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	require.NoError(t, err)
}

func TestDeploy_CopiesConfigFiles(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()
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
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertCalled(t, "CopyFiles", cfg.Files)
}

func TestDeploy_CopyFilesError(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()
	cfg.Files = map[string]string{
		"./config.yaml": "/app/config.yaml",
	}

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("CopyFiles", cfg.Files).Return(errors.New("permission denied"))

	err := DeployWithClient(cfg, mockClient, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to copy config files")
}

func TestDeploy_NoFiles_SkipsCopyFiles(t *testing.T) {
	mockClient := new(MockDeployer)
	cfg := newTestConfig()
	// No files set

	mockClient.On("StackExists").Return(true, nil)
	mockClient.On("GetCurrentVersion").Return(1, nil)
	mockClient.On("MakeTempDir").Return("/tmp/build", nil)
	mockClient.On("Rsync", mock.Anything, "/tmp/build").Return(nil)
	mockClient.On("BuildImage", "/tmp/build", 2).Return(nil)
	mockClient.On("UpdateManifest", 2).Return(nil)
	mockClient.On("RolloutService", "myapp").Return(nil)
	mockClient.On("Cleanup", "/tmp/build").Return(nil)

	err := DeployWithClient(cfg, mockClient, nil)

	require.NoError(t, err)
	mockClient.AssertNotCalled(t, "CopyFiles", mock.Anything)
}
