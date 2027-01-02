package main

import (
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/byteink/ssd/config"
)

// printAllConfigs prints every service's resolved config, sorted by name. A
// service that fails validation is reported inline rather than aborting the
// dump, so one bad service does not hide the others; the first error is
// returned so the command still exits non-zero.
func printAllConfigs(w io.Writer, rootCfg *config.RootConfig) error {
	names := rootCfg.ListServices()
	sort.Strings(names)
	p := configWriter(w)
	var firstErr error
	for _, name := range names {
		p("\n  %s:\n", name)
		cfg, err := rootCfg.GetService(name)
		if err != nil {
			p("    error: %v\n", err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		printConfig(w, cfg, "    ")
	}
	return firstErr
}

// configWriter returns a printf that reports a failed write on stderr instead
// of returning it, so the config dump does not stop at the first broken pipe.
func configWriter(w io.Writer) func(string, ...interface{}) {
	return func(format string, args ...interface{}) {
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			fmt.Fprintf(os.Stderr, "failed to write config: %v\n", err)
		}
	}
}

func printConfig(w io.Writer, cfg *config.Config, indent string) {
	p := configWriter(w)
	p("%sname: %s\n", indent, cfg.Name)
	p("%sserver: %s\n", indent, cfg.Server)
	p("%sstack: %s\n", indent, cfg.Stack)
	p("%sstack_path: %s\n", indent, cfg.StackPath())
	if cfg.Domain != "" {
		p("%sdomain: %s\n", indent, cfg.Domain)
	}
	if cfg.Path != "" {
		p("%spath: %s\n", indent, cfg.Path)
	}
	// HTTPS defaults to true if not explicitly set
	https := true
	if cfg.HTTPS != nil {
		https = *cfg.HTTPS
	}
	p("%shttps: %v\n", indent, https)
	p("%sport: %d\n", indent, cfg.Port)
	if cfg.Image != "" {
		p("%simage: %s (pre-built)\n", indent, cfg.Image)
	}
	p("%sdockerfile: %s\n", indent, cfg.Dockerfile)
	p("%scontext: %s\n", indent, cfg.Context)
	if cfg.Image == "" {
		p("%simage: %s\n", indent, cfg.ImageName())
	}
	if len(cfg.Files) > 0 {
		p("%sfiles:\n", indent)
		for local, container := range cfg.Files {
			p("%s  %s -> %s\n", indent, local, container)
		}
	}
	// Values are printed exactly as configured — a ${secret:KEY} / ${env:KEY}
	// reference is never resolved here.
	printBuildInputs(p, indent, "build_args", cfg.BuildArgs)
	printBuildInputs(p, indent, "build_secrets", cfg.BuildSecrets)
	if cfg.RequireClean != nil {
		p("%srequire_clean: %v\n", indent, *cfg.RequireClean)
	}
	printHooks(p, indent, "pre_deploy", cfg.PreDeploy)
	printHooks(p, indent, "post_deploy", cfg.PostDeploy)
}

// printHooks prints one pre_deploy / post_deploy command list, if set.
func printHooks(p func(string, ...interface{}), indent, field string, cmds []string) {
	if len(cmds) == 0 {
		return
	}
	p("%s%s:\n", indent, field)
	for _, c := range cmds {
		p("%s  %s\n", indent, c)
	}
}

// printBuildInputs prints one build_args / build_secrets block, sorted, with
// values verbatim from the config — never resolved.
func printBuildInputs(p func(string, ...interface{}), indent, field string, entries map[string]string) {
	if len(entries) == 0 {
		return
	}
	p("%s%s:\n", indent, field)
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p("%s  %s: %s\n", indent, k, entries[k])
	}
}

// wantsHelp returns true if args contain -h, --help, or help.
func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "-h" || a == "--help" || a == "help" {
			return true
		}
	}
	return false
}

func printUsage() {
	fmt.Print(`ssd - SSH Deploy

Agentless remote deployment tool for Docker Compose stacks.
Reads ssd.yaml from the current directory, SSHs into the configured server,
builds/pulls Docker images, generates compose.yaml, and starts services.

No agent, no daemon, no CI required. Just SSH and Docker.

Usage:
  ssd <command> [arguments] [global flags]

Global flags (accepted on every command):
      --config PATH               Path to ssd config file (default: .ssd/ssd.yaml,
                                  falls back to ./ssd.yaml for legacy projects)
  -e, --env NAME                  Apply env overlay .ssd/ssd.<NAME>.yaml on top
                                  of the base config (deep-merge)

Commands:
  init                            Create ssd.yaml configuration file
  migrate                         Move legacy ./ssd.yaml into .ssd/ssd.yaml
  deploy|up|update [service...]   Build and deploy service(s), or all if omitted
  down [service]                  Stop services (or all if omitted)
  rm [service]                    Permanently remove services (or entire stack)
  restart [service]               Restart without rebuilding
  rollback [service]              Rollback to the previous version
  status [service]                Show container status
  logs [service] [-f]             View service logs
  config [service]                Show resolved configuration
  env <service> <set|list|rm>     Manage environment variables on the server
  secret <service> <set|list|rm>  Manage K8s secrets (k3s runtime only)
  prune [flags]                   Reclaim disk: orphans, images, build cache, dangling
  scale <service> <count>         Live-scale a service (does not edit ssd.yaml)
  provision                       Provision server with Docker and Traefik
  provision check                 Verify server readiness for ssd
  skill                           Install ssd skill for your coding agent
  completion                      Install or print shell completion (bash, zsh, fish)
  version                         Show ssd version
  help                            Show this help

Run 'ssd <command> help' or 'ssd <command> -h' for detailed help on any command.

Learn more: https://github.com/byteink/ssd
`)
}

func printDownHelp() {
	fmt.Print(`ssd down - Stop running services

Usage:
  ssd down                        Stop all services
  ssd down <service>              Stop a single service

Compose: runs 'docker compose stop'.
K3s: scales deployments to 0 replicas.

The services can be started again with 'ssd up'.

Examples:
  ssd down web
  ssd down
`)
}

func printRmHelp() {
	fmt.Print(`ssd rm - Permanently remove services from the server

Usage:
  ssd rm                          Remove all services and the stack directory
  ssd rm <service>                Remove a single service

Removes containers, env files, images, and all related resources.
With no arguments, also deletes the stack directory.
This action cannot be undone. Requires interactive confirmation.

Compose: stops containers, removes them, deletes images and env files.
K3s: deletes deployments, services, ingresses, configmaps, images, and env files.

To redeploy after removal, run 'ssd up'.

Examples:
  ssd rm web
  ssd rm
`)
}

func printRestartHelp() {
	fmt.Print(`ssd restart - Restart services without rebuilding

Usage:
  ssd restart                     Restart all services in the stack
  ssd restart <service>           Restart a single service

Runs 'docker compose restart' on the server. Does not rebuild images
or update configuration. Use 'ssd deploy' to apply changes.

Examples:
  ssd restart web
  ssd restart
`)
}

func printRollbackHelp() {
	fmt.Print(`ssd rollback - Rollback to the previous version

Usage:
  ssd rollback <service>          Rollback a service to its previous image version

Reads the current image tag from compose.yaml on the server, decrements the
version number, updates compose.yaml, and restarts the service.

Examples:
  ssd rollback web
  ssd rollback api
`)
}

func printStatusHelp() {
	fmt.Print(`ssd status - Show what is running in the stack

Usage:
  ssd status [service]            Whole stack, or one service when named
  ssd ps [service]                Alias of status

Prints one row per running instance: service, state (with health when the
runtime reports it), uptime, deployed image tag, and published ports. The
PORTS column is omitted when nothing publishes a port (the norm on k3s,
where traffic arrives through the Ingress).

Examples:
  ssd status
  ssd status web
  ssd ps
`)
}

func printLogsHelp() {
	fmt.Print(`ssd logs - View service logs

Usage:
  ssd logs [service] [-f]

Flags:
  -f, --follow                    Stream logs in real time (like tail -f)

Shows the last 100 lines of logs by default. Use -f to follow.

Examples:
  ssd logs web                    Show recent logs for web
  ssd logs web -f                 Follow logs for web in real time
  ssd logs                        Show recent logs for all services
`)
}

func printConfigHelp() {
	fmt.Print(`ssd config - Show resolved configuration

Usage:
  ssd config                      Show configuration for all services
  ssd config <service>            Show configuration for a specific service

Displays the fully resolved configuration after applying inheritance
(root-level server, stack, deploy strategy inherited by services). Runs
locally; the server is never contacted. A service whose configuration fails
validation is reported as "error: ..." under its name and the command exits 1.

build_args and build_secrets are shown exactly as configured: a ${secret:KEY}
or ${env:KEY} reference is printed unresolved, so no stored value is ever
displayed.

Examples:
  ssd config web
  ssd config
`)
}

func printEnvHelp() {
	fmt.Print(`ssd env - Manage environment variables on the server

Usage:
  ssd env <service> set KEY=VALUE Set or update an environment variable
  ssd env <service> list          List all environment variables
  ssd env <service> rm KEY        Remove an environment variable

Environment variables are stored in {service}.env files on the server
inside the stack directory (e.g., /stacks/myapp/web.env). These files
are referenced by compose.yaml via env_file and are created automatically
on first deploy with mode 600.

The env file is read, modified in memory, and written back atomically.
Values containing '=' are handled correctly (split on first '=' only).

Examples:
  # Set a database URL (value contains '=')
  ssd env api set DATABASE_URL=postgres://user:pass@host:5432/db?sslmode=require

  # Set multiple variables one at a time
  ssd env api set NODE_ENV=production
  ssd env api set PORT=3000
  ssd env api set SECRET_KEY=abc123

  # List all variables for a service
  ssd env api list

  # Remove a variable
  ssd env api rm OLD_SECRET

  # Variables are available inside containers via env_file in compose.yaml
  # No restart needed after set/rm - run 'ssd restart <service>' to apply

If 'env_file' is set in ssd.yaml for a service, it OVERWRITES any values
set via 'ssd env set' on every deploy. To manage env vars via CLI only,
remove 'env_file' from ssd.yaml first.

An env var can also be fed to the image build: reference it from a service's
build_args as ${env:KEY} (see 'ssd deploy -h').
`)
}

func printScaleHelp() {
	fmt.Print(`ssd scale - Live-scale a service

Usage:
  ssd scale <service> <count>

Scales a running service to the given replica count. Does NOT modify
ssd.yaml (matches 'kubectl scale' semantics). To persist the change,
edit 'deploy.replicas' in ssd.yaml.

Runtime behavior:
  k3s      k3s kubectl scale deployment/<service> --replicas=<count>
  compose  docker compose up -d --scale <service>=<count> --no-recreate
           (Compose honors scale natively; for scale >1 across restarts
           also set deploy.replicas in ssd.yaml and deploy with
           'docker compose --compatibility'.)

Examples:
  ssd scale web 3
  ssd scale worker 0           # scale down to zero
`)
}

func printPruneHelp() {
	fmt.Print(`ssd prune - Reclaim disk space on the server

Usage:
  ssd prune                       Remove services on server not in ssd.yaml (default)
  ssd prune --images              Remove old image tags beyond per-service retention
  ssd prune --build-cache         Remove build cache entries older than 168h
  ssd prune --dangling            Remove unreferenced (dangling) images
  ssd prune --all                 All of the above (orphans + images + build-cache + dangling)
  ssd prune --keep N              Override per-service retention for --images/--all
  ssd prune --dry-run             Preview candidates without removing
  ssd prune --images --dry-run    Combine flags freely

With no flags, prunes orphans only (preserves historical behavior).

Retention (for --images):
  Default is 2 (current + rollback target) per service.
  Image cleanup skips deletion when the manifest cannot be read or the
  current version is unknown.
  Configure in ssd.yaml:

    cleanup:
      retention: 3          # root default
    services:
      web:
        cleanup:
          retention: 5      # per-service override

  retention: 0 disables auto cleanup on deploy but --images still removes
  tags when explicitly invoked with --keep N.

Build cache prunes entries not touched for 168h (7 days). This is
opt-in only — never runs automatically on deploy.

Compose vs k3s:
  compose  docker builder prune / docker image prune / docker rmi
  k3s      sudo buildctl prune / nerdctl image prune / nerdctl rmi
           (buildkitd.sock is root-owned, so build-cache prune needs sudo)

Examples:
  ssd prune
  ssd prune --images --dry-run
  ssd prune --images --keep 3
  ssd prune --all
`)
}

func printSecretHelp() {
	fmt.Print(`ssd secret - Manage K8s secrets (k3s runtime only)

Usage:
  ssd secret <service> set KEY=VALUE  Set or update a secret
  ssd secret <service> list           List secret names (never the values)
  ssd secret <service> rm KEY         Remove a secret

Secrets are stored as K8s Secrets and injected as environment variables
into the container alongside ConfigMap env vars. Only available when
runtime is set to k3s in ssd.yaml.

Secrets work before the first deploy: 'set' creates the namespace and the
Secret if they are missing, and 'list' reports an empty list rather than an
error when the stack has not been deployed yet.

A secret can also be fed to the image build: reference it from a service's
build_secrets as ${secret:KEY} (see 'ssd deploy -h'). build_args works too,
but those values are recorded in the image history.

For compose runtime, use 'ssd env' instead.

Examples:
  ssd secret api set DATABASE_URL=postgres://user:pass@host/db
  ssd secret api list
  ssd secret api rm OLD_KEY
`)
}

func printProvisionHelp() {
	fmt.Print(`ssd provision - Provision a server for ssd deployments

Usage:
  ssd provision [flags]           Install runtime dependencies
  ssd provision check [flags]     Verify server readiness for ssd

Flags:
  --server STRING                 SSH host to provision (reads from ssd.yaml if omitted)
  --runtime STRING                Runtime to provision: "compose" (default) or "k3s"
  --email STRING                  Email for Let's Encrypt certificates (prompted if omitted)

Compose runtime (default):
  Installs Docker, Docker Compose, docker-rollout plugin, and sets up Traefik
  as a reverse proxy with automatic HTTPS via Let's Encrypt.

K3s runtime:
  Installs K3s, nerdctl, buildkit (systemd service), and configures Traefik
  ACME for automatic HTTPS. Nerdctl is configured to use K3s's containerd
  socket with namespace k8s.io.

All steps are idempotent and safe to run multiple times.

Examples:
  # Provision compose runtime (default)
  ssd provision --server myserver --email admin@example.com

  # Provision K3s runtime
  ssd provision --server myserver --runtime k3s --email admin@example.com

  # Provision using ssd.yaml (reads runtime and server)
  ssd provision

  # Check if server is ready
  ssd provision check
  ssd provision check --server myserver --runtime k3s
`)
}

func printProvisionCheckHelp() {
	fmt.Print(`ssd provision check - Verify server readiness for ssd

Usage:
  ssd provision check [flags]

Flags:
  --server STRING                 SSH host to check (reads from ssd.yaml if omitted)
  --runtime STRING                Runtime to check: "compose" (default) or "k3s"

Compose checks:
  Docker                          Docker engine is installed
  Docker Compose                  docker compose plugin is available
  docker-rollout                  Zero-downtime rollout plugin is installed
  traefik_web network             Docker network for Traefik routing exists
  Traefik                         Traefik reverse proxy is running

K3s checks:
  K3s                             K3s is installed and running
  kubectl                         kubectl is available
  nerdctl                         nerdctl is installed
  buildkitd                       buildkitd systemd service is active
  Traefik ingress                 Traefik ingress controller is running
  Traefik ACME                    Let's Encrypt is configured

Examples:
  # Check compose runtime (default)
  ssd provision check

  # Check K3s runtime
  ssd provision check --server myserver --runtime k3s
`)
}
