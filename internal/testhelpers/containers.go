package testhelpers

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// SSHContainer wraps an SSH server container for testing
type SSHContainer struct {
	Container testcontainers.Container
	Host      string
	Port      string
	User      string
	KeyPath   string
	tmpDir    string
}

// StartSSHContainer starts an OpenSSH server container for testing
func StartSSHContainer(ctx context.Context, t *testing.T) (*SSHContainer, error) {
	t.Helper()

	fixture, pubKey, err := newSSHFixture(ctx, "testuser")
	if err != nil {
		return nil, err
	}
	req := testcontainers.ContainerRequest{
		Image:              "linuxserver/openssh-server:latest",
		ExposedPorts:       []string{"2222/tcp"},
		HostConfigModifier: sshHostConfig("2222/tcp", false),
		Env: map[string]string{
			"PUID":            "1000",
			"PGID":            "1000",
			"TZ":              "UTC",
			"USER_NAME":       fixture.User,
			"PUBLIC_KEY":      string(pubKey),
			"SUDO_ACCESS":     "true",
			"PASSWORD_ACCESS": "false",
		},
		WaitingFor: wait.ForListeningPort("2222/tcp").WithStartupTimeout(120 * time.Second),
	}

	sandbox, err := fixture.start(ctx, req, "2222")
	if err != nil {
		return nil, err
	}
	// The OpenSSH image provisions the user after opening the port.
	time.Sleep(3 * time.Second)
	return sandbox, nil
}

// Only the local test client needs SSH. Request one IPv4 mapping instead of
// Docker's default wildcard bindings on both address families.
func sshHostConfig(port string, privileged bool) func(*container.HostConfig) {
	return func(host *container.HostConfig) {
		host.Privileged = privileged
		host.PortBindings = network.PortMap{
			network.MustParsePort(port): {{HostIP: netip.AddrFrom4([4]byte{127, 0, 0, 1}), HostPort: "0"}},
		}
	}
}

func newSSHFixture(ctx context.Context, user string) (*SSHContainer, []byte, error) {
	// Create temporary directory for SSH keys
	tmpDir, err := os.MkdirTemp("", "ssd-test-*")
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create temp dir: %w", err)
	}

	fixture := &SSHContainer{User: user, tmpDir: tmpDir}
	fixture.KeyPath = filepath.Join(tmpDir, "test_key")
	pubKeyPath := fixture.KeyPath + ".pub"

	// Generate key using ssh-keygen
	cmd := exec.Command("ssh-keygen", "-t", "ed25519", "-f", fixture.KeyPath, "-N", "", "-q")
	if err := cmd.Run(); err != nil {
		fixture.Cleanup(ctx)
		return nil, nil, fmt.Errorf("failed to generate SSH key: %w", err)
	}

	pubKey, err := os.ReadFile(pubKeyPath)
	if err != nil {
		fixture.Cleanup(ctx)
		return nil, nil, fmt.Errorf("failed to read public key: %w", err)
	}

	return fixture, pubKey, nil
}

func (fixture *SSHContainer) start(ctx context.Context, req testcontainers.ContainerRequest, sshPort string) (*SSHContainer, error) {
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	fixture.Container = container
	if err != nil {
		fixture.Cleanup(ctx)
		return nil, fmt.Errorf("failed to start container: %w", err)
	}

	host, err := container.Host(ctx)
	if err != nil {
		fixture.Cleanup(ctx)
		return nil, fmt.Errorf("failed to get container host: %w", err)
	}

	port, err := container.MappedPort(ctx, sshPort)
	if err != nil {
		fixture.Cleanup(ctx)
		return nil, fmt.Errorf("failed to get mapped port: %w", err)
	}

	fixture.Host = host
	fixture.Port = port.Port()
	return fixture, nil
}

// SSHCommand returns a configured SSH command for this container
func (s *SSHContainer) SSHCommand(command string) *exec.Cmd {
	args := []string{
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
		"-i", s.KeyPath,
		"-p", s.Port,
		fmt.Sprintf("%s@%s", s.User, s.Host),
		command,
	}
	return exec.Command("ssh", args...)
}

// RunSSH executes a command via SSH and returns the output
func (s *SSHContainer) RunSSH(command string) (string, error) {
	cmd := s.SSHCommand(command)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("SSH command failed: %s\nstderr: %s", err, stderr.String())
	}
	return stdout.String(), nil
}

// WriteSSHConfig writes a temporary SSH config file for use with this container
func (s *SSHContainer) WriteSSHConfig(hostAlias string) (string, error) {
	configContent := fmt.Sprintf(`Host %s
    HostName %s
    Port %s
    User %s
    IdentityFile %s
    StrictHostKeyChecking no
    UserKnownHostsFile /dev/null
    LogLevel ERROR
`, hostAlias, s.Host, s.Port, s.User, s.KeyPath)

	configPath := filepath.Join(s.tmpDir, "ssh_config")
	if err := os.WriteFile(configPath, []byte(configContent), 0600); err != nil {
		return "", fmt.Errorf("failed to write SSH config: %w", err)
	}
	return configPath, nil
}

// Cleanup terminates the container and removes temp files
func (s *SSHContainer) Cleanup(ctx context.Context) {
	if s.Container != nil {
		if err := s.Container.Terminate(ctx); err != nil {
			log.Printf("failed to terminate container: %v", err)
		}
	}
	if s.tmpDir != "" {
		if err := os.RemoveAll(s.tmpDir); err != nil {
			log.Printf("failed to cleanup temp dir: %v", err)
		}
	}
}

// SSHConfigExecutor is a custom executor that uses a specific SSH config file
type SSHConfigExecutor struct {
	ConfigPath string
	stdout     io.Writer // nil → os.Stdout
	stderr     io.Writer // nil → os.Stderr
}

// SetOutput overrides the writers used by RunInteractive. Passing nil for a
// writer restores the default (os.Stdout / os.Stderr). Mirrors
// remote.RealExecutor.SetOutput so this helper satisfies
// remote.CommandExecutor. Not safe for concurrent use — set, run, restore
// from a single goroutine.
func (e *SSHConfigExecutor) SetOutput(stdout, stderr io.Writer) {
	e.stdout = stdout
	e.stderr = stderr
}

// Run executes a command using the custom SSH config
func (e *SSHConfigExecutor) Run(ctx context.Context, name string, args ...string) (string, error) {
	args = e.injectSSHConfig(name, args)
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("command failed: %s\n%s", err, stderr.String())
	}
	return stdout.String(), nil
}

// RunInteractive executes a command with output streamed to the configured
// writers (defaults: os.Stdout / os.Stderr, overridable via SetOutput).
func (e *SSHConfigExecutor) RunInteractive(ctx context.Context, name string, args ...string) error {
	args = e.injectSSHConfig(name, args)
	cmd := exec.CommandContext(ctx, name, args...)
	out := e.stdout
	if out == nil {
		out = os.Stdout
	}
	errW := e.stderr
	if errW == nil {
		errW = os.Stderr
	}
	cmd.Stdout = out
	cmd.Stderr = errW
	return cmd.Run()
}

// injectSSHConfig modifies command args to use the custom SSH config
func (e *SSHConfigExecutor) injectSSHConfig(name string, args []string) []string {
	switch name {
	case "ssh":
		// Inject -F flag for SSH config
		newArgs := []string{"-F", e.ConfigPath}
		return append(newArgs, args...)
	case "rsync":
		// Inject -e flag to use SSH with custom config
		sshCmd := fmt.Sprintf("ssh -F %s", e.ConfigPath)
		newArgs := []string{"-e", sshCmd}
		return append(newArgs, args...)
	case "bash":
		// Client.Rsync runs `bash -c "git archive … | ssh <server> …"`. The
		// inner ssh is not a top-level command, so the case above never sees
		// it. Rewrite the pipeline string to thread -F into that nested ssh,
		// matching the "ssh" case so the test config is honored.
		out := make([]string, len(args))
		copy(out, args)
		for i, a := range out {
			if strings.Contains(a, "| ssh ") {
				out[i] = strings.Replace(a, "| ssh ", fmt.Sprintf("| ssh -F %s ", e.ConfigPath), 1)
			}
		}
		return out
	default:
		return args
	}
}

// StartSSHDockerContainer starts a privileged container with both SSH server and Docker daemon
// for integration tests that need to build Docker images via SSH
func StartSSHDockerContainer(ctx context.Context, t *testing.T) (*SSHContainer, error) {
	t.Helper()

	fixture, pubKey, err := newSSHFixture(ctx, "root")
	if err != nil {
		return nil, err
	}
	return fixture.start(ctx, dockerSandboxRequest(pubKey), "22")
}

func dockerSandboxRequest(pubKey []byte) testcontainers.ContainerRequest {
	// Use docker:dind with SSH server installed via lifecycle hooks
	return testcontainers.ContainerRequest{
		Image:              "docker:dind",
		ExposedPorts:       []string{"22/tcp"},
		HostConfigModifier: sshHostConfig("22/tcp", true),
		Cmd:                []string{"dockerd", "--host=unix:///var/run/docker.sock"},
		Env:                map[string]string{"DOCKER_HOST": "unix:///var/run/docker.sock"},
		WaitingFor:         wait.ForExec([]string{"docker", "info"}).WithStartupTimeout(120 * time.Second),
		LifecycleHooks: []testcontainers.ContainerLifecycleHooks{
			{
				PostStarts: []testcontainers.ContainerHook{
					func(ctx context.Context, container testcontainers.Container) error {
						// Install and configure SSH server
						commands := [][]string{
							{"apk", "add", "--no-cache", "openssh-server", "openssh-client", "rsync", "bash"},
							{"ssh-keygen", "-A"},
							{"mkdir", "-p", "/root/.ssh"},
							{"chmod", "700", "/root/.ssh"},
							{"sh", "-c", "echo 'PermitRootLogin yes' >> /etc/ssh/sshd_config"},
							{"sh", "-c", "echo 'PubkeyAuthentication yes' >> /etc/ssh/sshd_config"},
							{"sh", "-c", fmt.Sprintf("echo '%s' > /root/.ssh/authorized_keys", string(pubKey))},
							{"chmod", "600", "/root/.ssh/authorized_keys"},
							{"/usr/sbin/sshd"},
						}
						for _, cmdArgs := range commands {
							exitCode, _, err := container.Exec(ctx, cmdArgs)
							if err != nil {
								return fmt.Errorf("failed to execute %v: %w", cmdArgs, err)
							}
							if exitCode != 0 {
								return fmt.Errorf("command %v failed with exit code %d", cmdArgs, exitCode)
							}
						}
						return nil
					},
				},
			},
		},
	}
}
