//go:build e2e

package deploy

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/byteink/ssd/config"
	"github.com/byteink/ssd/internal/testhelpers"
	"github.com/byteink/ssd/remote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// E2E tests run the real DeployWithClient path against an isolated
// docker-in-docker sandbox — a privileged container that runs its own Docker
// daemon plus sshd. ssd SSHes in and does real `docker build` / `docker
// compose` / `docker rollout` entirely inside that container, so the host
// Docker is never touched and everything is torn down with the sandbox.
//
// Two modes, mirroring how the toolchain is installed by `ssd provision`:
//   - fast (default, CI): recreate strategy, compose plugin only.
//   - full (SSD_E2E_FULL set, run locally before release): rollout strategy,
//     docker-rollout plugin installed exactly as provision installs it.
func e2eFullMode() bool { return os.Getenv("SSD_E2E_FULL") != "" }

// gitInitCommitE2E makes dir a git repo with one commit. Client.Rsync ships the
// build context via `git archive HEAD`, so the context must be a committed repo.
func gitInitCommitE2E(t *testing.T, dir string) {
	t.Helper()
	cmds := [][]string{
		{"git", "-C", dir, "init"},
		{"git", "-C", dir, "config", "user.email", "test@test.com"},
		{"git", "-C", dir, "config", "user.name", "Test"},
		{"git", "-C", dir, "add", "-A"},
		{"git", "-C", dir, "commit", "-m", "test"},
	}
	for _, c := range cmds {
		out, err := exec.Command(c[0], c[1:]...).CombinedOutput()
		require.NoError(t, err, "command %v failed: %s", c, string(out))
	}
}

// setupE2EEnvironment starts the DinD sandbox, provisions it for the active
// mode, and returns a ready single-service config.
func setupE2EEnvironment(t *testing.T) (*testhelpers.SSHContainer, *config.Config) {
	t.Helper()
	ctx := context.Background()

	sandbox, err := testhelpers.StartSSHDockerContainer(ctx, t)
	require.NoError(t, err, "failed to start dind sandbox")
	t.Cleanup(func() { sandbox.Cleanup(ctx) })

	// Side effect: writes ssh_config next to the key; newE2EClient reads it back.
	_, err = sandbox.WriteSSHConfig("testserver")
	require.NoError(t, err)

	// Provision the sandbox like `ssd provision`: compose plugin always,
	// docker-rollout only for the full-fidelity local run.
	provision := []string{"apk add --no-cache docker-cli-compose git"}
	strategy := "recreate"
	if e2eFullMode() {
		provision = append(provision,
			"apk add --no-cache curl",
			"mkdir -p /root/.docker/cli-plugins",
			"curl -fsSL https://raw.githubusercontent.com/wowu/docker-rollout/main/docker-rollout "+
				"-o /root/.docker/cli-plugins/docker-rollout",
			"chmod +x /root/.docker/cli-plugins/docker-rollout")
		strategy = "rollout"
	}
	for _, cmd := range provision {
		_, err := sandbox.RunSSH(cmd)
		require.NoError(t, err, "provision step failed: %s", cmd)
	}

	if e2eFullMode() {
		digest, err := sandbox.RunSSH("sha256sum /root/.docker/cli-plugins/docker-rollout")
		require.NoError(t, err)
		t.Logf("docker-rollout SHA-256 %s", strings.TrimSpace(digest))
	}

	// Stack root on the remote (sandbox user is root — no sudo needed).
	_, err = sandbox.RunSSH("mkdir -p /stacks")
	require.NoError(t, err)

	// Local build context: a committed git repo with a long-lived container.
	projectDir := t.TempDir()
	dockerfile := "FROM alpine:latest\nCMD [\"sh\", \"-c\", \"echo running && sleep 3600\"]\n"
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "Dockerfile"), []byte(dockerfile), 0644))
	gitInitCommitE2E(t, projectDir)

	cfg := &config.Config{
		Name:       "testapp",
		Server:     "testserver",
		Stack:      "/stacks/testapp",
		Dockerfile: "./Dockerfile",
		Context:    projectDir,
		Deploy:     &config.DeployConfig{Strategy: strategy},
	}
	t.Logf("e2e mode: strategy=%s full=%v", strategy, e2eFullMode())

	return sandbox, cfg
}

// newE2EClient wires a remote client that talks to the sandbox via its SSH config.
func newE2EClient(t *testing.T, sandbox *testhelpers.SSHContainer, cfg *config.Config) *remote.Client {
	t.Helper()
	sshConfigPath := filepath.Join(filepath.Dir(sandbox.KeyPath), "ssh_config")
	executor := &testhelpers.SSHConfigExecutor{ConfigPath: sshConfigPath}
	return remote.NewClientWithExecutor(cfg, executor)
}

// deployE2E runs one full deploy and returns the captured reporter output.
func deployE2E(t *testing.T, cfg *config.Config, client *remote.Client) string {
	t.Helper()
	out := new(strings.Builder)
	err := DeployWithClient(cfg, client, &Options{Output: out})
	require.NoError(t, err, "deploy failed; output:\n%s", out.String())
	return out.String()
}

func TestE2E_FirstDeploy(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}
	ctx := context.Background()

	sandbox, cfg := setupE2EEnvironment(t)
	client := newE2EClient(t, sandbox, cfg)

	out := deployE2E(t, cfg, client)

	// Fresh stack starts at version 0 → first deploy is version 1.
	version, err := client.GetCurrentVersion(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, version, "version should be 1 after first deploy")

	imageTag := fmt.Sprintf("%s:1", cfg.ImageName())
	images, err := sandbox.RunSSH("docker images --format '{{.Repository}}:{{.Tag}}'")
	require.NoError(t, err)
	assert.Contains(t, images, imageTag, "built image should exist in the sandbox")

	compose, err := sandbox.RunSSH(fmt.Sprintf("cat %s/compose.yaml", cfg.Stack))
	require.NoError(t, err)
	assert.Contains(t, compose, imageTag, "compose.yaml should reference the new tag")

	assert.Contains(t, out, "Deployed testapp version 1 successfully")
}

func TestE2E_UpgradeDeploy(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}
	ctx := context.Background()

	sandbox, cfg := setupE2EEnvironment(t)
	client := newE2EClient(t, sandbox, cfg)

	// First deploy establishes version 1; second must increment to 2.
	deployE2E(t, cfg, client)
	v1, err := client.GetCurrentVersion(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, v1)

	out := deployE2E(t, cfg, client)

	v2, err := client.GetCurrentVersion(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, v2, "second deploy should increment to version 2")

	compose, err := sandbox.RunSSH(fmt.Sprintf("cat %s/compose.yaml", cfg.Stack))
	require.NoError(t, err)
	assert.Contains(t, compose, fmt.Sprintf("%s:2", cfg.ImageName()))
	assert.NotContains(t, compose, fmt.Sprintf("%s:1", cfg.ImageName()))
	assert.Contains(t, out, "Version: 1 → 2")
}

func TestE2E_VerifyContainerRunning(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}

	sandbox, cfg := setupE2EEnvironment(t)
	client := newE2EClient(t, sandbox, cfg)

	deployE2E(t, cfg, client)

	// The container sleeps 3600s, so it stays Up after deploy returns.
	ps, err := sandbox.RunSSH("docker ps --format '{{.Image}}\\t{{.Status}}'")
	require.NoError(t, err)
	assert.Contains(t, ps, cfg.ImageName(), "deployed container should be running")
	assert.Contains(t, ps, "Up", "container status should be Up")
}

// GetStatus is what `ssd status` / `ssd ps` renders. Against a real docker
// daemon it must report the deployed service as running, carry the tag the
// deploy just produced, and honour the service filter.
func TestE2E_GetStatus(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}
	ctx := context.Background()

	sandbox, cfg := setupE2EEnvironment(t)
	client := newE2EClient(t, sandbox, cfg)

	deployE2E(t, cfg, client)

	rows, err := client.GetStatus(ctx, "")
	require.NoError(t, err)
	require.Len(t, rows, 1, "the stack has exactly one service")
	assert.Equal(t, cfg.Name, rows[0].Service)
	assert.Equal(t, "running", rows[0].State)
	assert.Equal(t, "1", rows[0].Version, "first deploy is tag 1")
	assert.NotEqual(t, "-", rows[0].Uptime, "a running container has an uptime")

	// Named service narrows to that service.
	named, err := client.GetStatus(ctx, cfg.Name)
	require.NoError(t, err)
	require.Len(t, named, 1)
	assert.Equal(t, cfg.Name, named[0].Service)

	// A stopped service must still be listed (that is what --all buys) and
	// report no uptime — otherwise `ssd status` would silently hide the one
	// service the user is trying to debug.
	_, err = sandbox.RunSSH(fmt.Sprintf("cd %s && docker compose stop", cfg.StackPath()))
	require.NoError(t, err)

	stopped, err := client.GetStatus(ctx, "")
	require.NoError(t, err)
	require.Len(t, stopped, 1, "a stopped service must still be listed")
	assert.Equal(t, "exited", stopped[0].State)
	assert.Equal(t, "-", stopped[0].Uptime)
}

func TestE2E_VersionIncrement(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}
	ctx := context.Background()

	sandbox, cfg := setupE2EEnvironment(t)
	client := newE2EClient(t, sandbox, cfg)

	for expected := 1; expected <= 3; expected++ {
		deployE2E(t, cfg, client)
		got, err := client.GetCurrentVersion(ctx)
		require.NoError(t, err)
		assert.Equal(t, expected, got, "deploy %d should produce version %d", expected, expected)
	}
}

func TestE2E_RsyncExclusions(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}
	ctx := context.Background()

	sandbox, cfg := setupE2EEnvironment(t)
	client := newE2EClient(t, sandbox, cfg)

	// git archive ships only tracked files. A tracked source file must arrive;
	// .git internals and a .gitignored dir must not.
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Context, "app.go"), []byte("package main"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Context, ".gitignore"), []byte("node_modules/\n"), 0644))
	require.NoError(t, os.MkdirAll(filepath.Join(cfg.Context, "node_modules"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Context, "node_modules", "junk.txt"), []byte("junk"), 0644))
	gitInitCommitE2E(t, cfg.Context)

	remoteDir, err := client.MakeTempDir(ctx)
	require.NoError(t, err)
	defer func() { _ = client.Cleanup(ctx, remoteDir) }()

	require.NoError(t, client.Rsync(ctx, cfg.Context, remoteDir))

	listing, err := sandbox.RunSSH(fmt.Sprintf("ls -a %s", remoteDir))
	require.NoError(t, err)
	assert.Contains(t, listing, "app.go", "tracked file should be synced")
	assert.Contains(t, listing, "Dockerfile", "tracked file should be synced")
	assert.NotContains(t, listing, "node_modules", ".gitignored dir must not be synced")
	assert.NotContains(t, listing, ".git\n", ".git internals must not be synced")
}

func TestE2E_DeploymentLocking(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}

	sandbox, cfg := setupE2EEnvironment(t)
	client := newE2EClient(t, sandbox, cfg)

	// Hold the stack lock, then start a deploy: it must stay blocked while the
	// lock is held and complete once released. (The 5-minute acquire timeout
	// itself is covered by TestAcquireLock — re-proving it here would mean a
	// 5-minute wait.)
	unlock, err := acquireLockWithTimeout(cfg.StackPath(), 2*time.Second)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- DeployWithClient(cfg, client, nil) }()

	select {
	case err := <-done:
		t.Fatalf("deploy proceeded while the lock was held: %v", err)
	case <-time.After(3 * time.Second):
		// Still blocked on the lock, as required.
	}

	unlock()

	select {
	case err := <-done:
		require.NoError(t, err, "deploy should succeed after the lock is released")
	case <-time.After(3 * time.Minute):
		t.Fatal("deploy did not complete after the lock was released")
	}
}

// buildArgDockerfile both consumes the build args and echoes one back, so the
// build output would leak the credential if it were not masked.
const buildArgDockerfile = `FROM alpine:latest
ARG APP_TOKEN
ARG BUILD_CHANNEL
RUN echo "token=$APP_TOKEN channel=$BUILD_CHANNEL" > /baked.txt && cat /baked.txt
CMD ["sh", "-c", "echo running && sleep 3600"]
`

// A real deploy must resolve a ${secret:} reference from what is stored on the
// server, bake it into the image, and keep it out of the deploy output.
func TestE2E_BuildArgsResolvedAndMasked(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}
	ctx := context.Background()

	sandbox, cfg := setupE2EEnvironment(t)

	require.NoError(t, os.WriteFile(filepath.Join(cfg.Context, "Dockerfile"), []byte(buildArgDockerfile), 0644))
	gitInitCommitE2E(t, cfg.Context)

	cfg.BuildArgs = map[string]string{
		"APP_TOKEN":     "${secret:APP_TOKEN}",
		"BUILD_CHANNEL": "stable",
	}
	client := newE2EClient(t, sandbox, cfg)

	// Compose has no secret store, so ${secret:} resolves from the service
	// env file — the same value `ssd env set` writes.
	const token = "s3cr3t-token-value"
	require.NoError(t, client.SetEnvVar(ctx, cfg.Name, "APP_TOKEN", token))

	out := deployE2E(t, cfg, client)

	baked, err := sandbox.RunSSH(fmt.Sprintf("docker run --rm %s:1 cat /baked.txt", cfg.ImageName()))
	require.NoError(t, err)
	assert.Contains(t, baked, "token="+token, "the resolved value must reach the build")
	assert.Contains(t, baked, "channel=stable", "literal build args pass through too")

	assert.Contains(t, out, "APP_TOKEN", "key names are logged")
	assert.NotContains(t, out, token, "the resolved value must never reach the deploy output")
}

// A reference to a key that is not on the server aborts before anything is
// built — no image, no half-deployed stack.
func TestE2E_BuildArgsMissingKeyAbortsDeploy(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}

	sandbox, cfg := setupE2EEnvironment(t)

	require.NoError(t, os.WriteFile(filepath.Join(cfg.Context, "Dockerfile"), []byte(buildArgDockerfile), 0644))
	gitInitCommitE2E(t, cfg.Context)

	cfg.BuildArgs = map[string]string{"APP_TOKEN": "${env:APP_TOKEN}"}
	client := newE2EClient(t, sandbox, cfg)

	out := new(strings.Builder)
	err := DeployWithClient(cfg, client, &Options{Output: out})

	require.Error(t, err, "a missing build arg reference must abort the deploy")
	assert.Contains(t, err.Error(), "APP_TOKEN")

	images, sshErr := sandbox.RunSSH("docker images --format '{{.Repository}}:{{.Tag}}'")
	require.NoError(t, sshErr)
	assert.NotContains(t, images, cfg.ImageName(), "nothing may be built when a reference is missing")
}

// buildSecretDockerfile hashes the mounted secret instead of echoing it: the
// Dockerfile text must not contain the value, or the image-history assertion
// below would be matching the Dockerfile rather than the credential.
const buildSecretDockerfile = `FROM alpine:latest
RUN --mount=type=secret,id=APP_TOKEN \
    sha256sum /run/secrets/APP_TOKEN | cut -d" " -f1 > /marker.txt
CMD ["sh", "-c", "echo running && sleep 3600"]
`

// A real deploy with build_secrets: the credential reaches the build, and
// unlike build_args it never lands in the image or its history.
func TestE2E_BuildSecretsNeverEnterTheImage(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}
	ctx := context.Background()

	sandbox, cfg := setupE2EEnvironment(t)

	require.NoError(t, os.WriteFile(filepath.Join(cfg.Context, "Dockerfile"), []byte(buildSecretDockerfile), 0644))
	gitInitCommitE2E(t, cfg.Context)

	cfg.BuildSecrets = map[string]string{"APP_TOKEN": "${secret:APP_TOKEN}"}
	client := newE2EClient(t, sandbox, cfg)

	const token = "s3cr3t-token-value"
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
	require.NoError(t, client.SetEnvVar(ctx, cfg.Name, "APP_TOKEN", token))

	out := deployE2E(t, cfg, client)

	marker, err := sandbox.RunSSH(fmt.Sprintf("docker run --rm %s:1 cat /marker.txt", cfg.ImageName()))
	require.NoError(t, err)
	assert.Equal(t, want, strings.TrimSpace(marker), "the build must have seen the secret value")

	history, err := sandbox.RunSSH(fmt.Sprintf("docker history --no-trunc %s:1", cfg.ImageName()))
	require.NoError(t, err)
	assert.NotContains(t, history, token, "a build secret must never reach the image history")

	assert.Contains(t, out, "Build secrets: APP_TOKEN", "key names are logged")
	assert.NotContains(t, out, token, "the resolved value must never reach the deploy output")

	leftovers, err := sandbox.RunSSH("find /tmp -name APP_TOKEN 2>/dev/null | wc -l")
	require.NoError(t, err)
	assert.Equal(t, "0", strings.TrimSpace(leftovers), "the secret file must not survive the build")
}

// The contrast that justifies the feature: the same credential passed as a
// build arg IS recorded in the image history.
func TestE2E_BuildArgsDoLandInImageHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}
	ctx := context.Background()

	sandbox, cfg := setupE2EEnvironment(t)

	dockerfile := "FROM alpine:latest\nARG APP_TOKEN\nRUN echo ok > /marker.txt\nCMD [\"sh\", \"-c\", \"sleep 3600\"]\n"
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Context, "Dockerfile"), []byte(dockerfile), 0644))
	gitInitCommitE2E(t, cfg.Context)

	cfg.BuildArgs = map[string]string{"APP_TOKEN": "${env:APP_TOKEN}"}
	client := newE2EClient(t, sandbox, cfg)

	const token = "s3cr3t-token-value"
	require.NoError(t, client.SetEnvVar(ctx, cfg.Name, "APP_TOKEN", token))

	deployE2E(t, cfg, client)

	history, err := sandbox.RunSSH(fmt.Sprintf("docker history --no-trunc %s:1", cfg.ImageName()))
	require.NoError(t, err)
	assert.Contains(t, history, token,
		"build args are recorded in image history — this is why build_secrets exists")
}

func TestE2E_TargetedDeployIsolation(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}
	sandbox, backend := setupE2EEnvironment(t)
	backend.Name = "backend"
	deployE2E(t, backend, newE2EClient(t, sandbox, backend))

	web := *backend
	web.Name = "web"
	web.DependsOn = config.Dependencies{{Name: "backend"}}
	web.PreDeploy = []string{"echo pre >> hooks"}
	web.PostDeploy = []string{"echo post >> hooks"}
	backend.EnvFile = filepath.Join(t.TempDir(), "backend.env")
	require.NoError(t, os.WriteFile(backend.EnvFile, []byte("DUMMY=changed\n"), 0600))
	opts := &Options{AllServices: map[string]*config.Config{"web": &web, "backend": backend}}
	client := newE2EClient(t, sandbox, &web)
	inStack := func(cmd string) string {
		t.Helper()
		out, err := client.SSH(t.Context(), "cd /stacks/testapp && "+cmd)
		require.NoError(t, err)
		return strings.TrimSpace(out)
	}

	id := inStack("docker compose ps -q backend")
	require.NotEmpty(t, id)
	require.NoError(t, DeployWithClient(&web, client, opts))
	assert.Equal(t, id, inStack("docker compose ps -q backend"))
	assert.Equal(t, "changed", inStack("cut -d= -f2 backend.env"))
	webID := inStack("docker compose ps -q web")
	require.NotEmpty(t, webID)
	assert.Equal(t, "ssd-testapp-web:1", inStack("docker inspect -f '{{.Config.Image}}' $(docker compose ps -q web)"))
	require.NoError(t, os.WriteFile(backend.EnvFile, []byte("DUMMY=again\n"), 0600))
	require.NoError(t, DeployWithClient(&web, client, opts))
	require.NotEqual(t, webID, inStack("docker compose ps -q web"))
	assert.Equal(t, "ssd-testapp-web:2", inStack("docker inspect -f '{{.Config.Image}}' $(docker compose ps -q web)"))
	assert.Equal(t, id, inStack("docker compose ps -q backend"))
	assert.Equal(t, "again", inStack("cut -d= -f2 backend.env"))
	assert.Empty(t, inStack("find . -name '.ssd-rollout.*'"))
	manifest := inStack("cat compose.yaml")
	inStack("docker compose stop backend")
	assert.ErrorContains(t, DeployWithClient(&web, client, opts), "dependency backend is not running")
	assert.Empty(t, inStack("docker compose ps -q backend"))
	assert.Equal(t, manifest, inStack("cat compose.yaml"))

	inStack("docker compose start backend")
	inStack("sed -i 's/ssd-testapp-backend:1/ssd-testapp-backend:1bad/' compose.yaml")
	bad := inStack("cat compose.yaml")
	require.Contains(t, bad, "ssd-testapp-backend:1bad")
	assert.ErrorContains(t, DeployWithClient(&web, client, opts), "failed to preserve versions")
	assert.Equal(t, bad, inStack("cat compose.yaml"))
	events, err := os.ReadFile(filepath.Join(web.Context, "hooks"))
	require.NoError(t, err)
	assert.Equal(t, "pre\npost\npre\npost\npre\npre\n", string(events))
}

// Isolating a rollout must not bypass a health condition on a running dependency.
func TestE2E_ConditionalDependency(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping E2E test in short mode")
	}
	sandbox, db := setupE2EEnvironment(t)
	db.Name = "db"
	db.HealthCheck = &config.HealthCheck{Cmd: "test -f /ready", Interval: "1s", Timeout: "1s", Retries: 1}
	deployE2E(t, db, newE2EClient(t, sandbox, db))
	web := *db
	web.Name = "web"
	web.HealthCheck = nil
	web.DependsOn = config.Dependencies{{Name: "db", Condition: "service_healthy"}}
	opts := &Options{AllServices: map[string]*config.Config{"web": &web, "db": db}}
	client := newE2EClient(t, sandbox, &web)
	run := func(cmd string) string {
		t.Helper()
		out, err := client.SSH(t.Context(), "cd /stacks/testapp && "+cmd)
		require.NoError(t, err)
		return strings.TrimSpace(out)
	}
	id := run("docker compose ps -q db")
	require.NotEmpty(t, id)
	health := func() string { return run("docker inspect -f '{{.State.Health.Status}}' " + id) }
	require.Eventually(t, func() bool { return health() == "unhealthy" }, 15*time.Second, time.Second)
	before := run("cat compose.yaml")
	require.ErrorContains(t, DeployWithClient(&web, client, opts), "service_healthy")
	assert.Equal(t, before, run("cat compose.yaml"))
	assert.Equal(t, id, run("docker compose ps -q db"))
	run("docker exec " + id + " touch /ready")
	require.Eventually(t, func() bool { return health() == "healthy" }, 15*time.Second, time.Second)
	require.NoError(t, DeployWithClient(&web, client, opts))
	assert.NotEmpty(t, run("docker compose ps -q web"))
	assert.Equal(t, id, run("docker compose ps -q db"))
}
