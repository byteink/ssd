package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"al.essio.dev/pkg/shellescape"

	"github.com/byteink/ssd/cleanup"
	"github.com/byteink/ssd/config"
	"github.com/byteink/ssd/deploy"
	"github.com/byteink/ssd/remote"
	"github.com/byteink/ssd/runtime"
	"github.com/byteink/ssd/ui"
)

// deployServiceBuildOnly builds/pulls the image for a service without starting it.
// Used by deploy-all: build everything first, then docker compose up -d once.
func deployServiceBuildOnly(rootCfg *config.RootConfig, serviceName string, allServices map[string]*config.Config, pending []string) error {
	cfg, err := rootCfg.GetService(serviceName)
	if err != nil {
		return err
	}

	client := runtime.New(rootCfg.Runtime, cfg)
	opts := &deploy.Options{
		Reporter:      ui.New(os.Stdout),
		AllServices:   allServices,
		BuildOnly:     true,
		PendingBuilds: pending,
		Runtime:       rootCfg.Runtime,
	}
	// BuildOnly deploys don't start services, so no tag cleanup here —
	// the full-deploy pass that follows will handle cleanup per service.

	return deploy.DeployWithClient(cfg, client, opts)
}

// tagCleanerFor returns a deploy.TagCleaner backed by the real runtime
// cleanup implementation. Returns nil when the client doesn't expose SSH
// (shouldn't happen for compose/k3s clients, but keeps the contract safe).
func tagCleanerFor(rt string, client remote.RemoteClient) deploy.TagCleaner {
	return &deployTagCleaner{cleaner: cleanup.NewCleaner(rt, client)}
}

type deployTagCleaner struct {
	cleaner cleanup.ImageCleaner
}

func (d *deployTagCleaner) PruneOldTags(ctx context.Context, image string, retention, running int) error {
	_, err := cleanup.PruneOldTags(ctx, d.cleaner, image, retention, running)
	return err
}

var version = "dev"

// errorFmt is the standard fmt.Printf format for printing an error to
// stdout before os.Exit(1). Centralised so the wording is consistent.
const errorFmt = "Error: %v\n"

// Global flags: --config and --env/-e are accepted on every command and
// stripped from args before the command-specific parser sees them. They
// only apply to commands that load ssd.yaml; runtime-only commands (init,
// skill, version, help) ignore them.
var (
	globalConfigPath string
	globalEnvName    string
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}

	command := os.Args[1]
	args := os.Args[2:]

	// __complete is the hidden helper invoked by shell completion
	// scripts. It must not load ssd.yaml eagerly nor parse global
	// flags through the normal path: the user is mid-type and any
	// error message would clobber their terminal. Handle it before
	// extractGlobalFlags so a typo on the line being completed (e.g.
	// a half-written --config) doesn't kill the completion call.
	if command == "__complete" {
		runComplete(args)
		return
	}

	// Strip global flags from args so existing per-command parsers stay
	// untouched. Errors are reported to the user and abort the run.
	cleaned, err := extractGlobalFlags(args)
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}
	args = cleaned

	switch command {
	case "version", "-v", "--version":
		fmt.Printf("ssd version %s\n", version)
	case "deploy", "up", "update":
		runDeploy(args)
	case "down":
		runDown(args)
	case "rm":
		runRm(args)
	case "restart":
		runRestart(args)
	case "rollback":
		runRollback(args)
	case "status", "ps":
		runStatus(args)
	case "logs":
		runLogs(args)
	case "config":
		runConfig(args)
	case "env":
		runEnv(args)
	case "secret":
		runSecret(args)
	case "prune":
		runPrune(args)
	case "scale":
		runScale(args)
	case "init":
		runInit(args)
	case "migrate":
		runMigrate(args)
	case "skill":
		runSkill(args)
	case "provision":
		runProvision(args)
	case "completion":
		runCompletion(args)
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Printf("Unknown command: %s\n\n", command)
		printUsage()
		os.Exit(1)
	}
}

// extractGlobalFlags peels --config <path>, --config=<path>, --env <name>,
// --env=<name>, and -e <name> out of args. Recognised on every command;
// commands that don't load ssd.yaml simply ignore the resolved values.
// Stops at "--" to leave pass-through args alone (e.g. logs follow flags).
func extractGlobalFlags(args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i:]...)
			return out, nil
		}
		switch {
		case a == "--config":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("flag --config requires a value")
			}
			globalConfigPath = args[i+1]
			i++
		case strings.HasPrefix(a, "--config="):
			globalConfigPath = strings.TrimPrefix(a, "--config=")
		case a == "--env" || a == "-e":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("flag %s requires a value", a)
			}
			globalEnvName = args[i+1]
			i++
		case strings.HasPrefix(a, "--env="):
			globalEnvName = strings.TrimPrefix(a, "--env=")
		default:
			out = append(out, a)
		}
	}
	return out, nil
}

// loadRootConfig resolves and loads the ssd config using the global
// --config and --env flags. Exits on error.
//
// As a side effect, prints layout-related warnings to stderr:
//   - both .ssd/ssd.yaml and ./ssd.yaml exist (delete the legacy one)
//   - only ./ssd.yaml exists (suggest `ssd migrate`)
//
// The warning is only emitted when --config was not given, since an
// explicit path means the user is being deliberate about which file.
func loadRootConfig() *config.RootConfig {
	rootCfg, _, err := config.Resolve(globalConfigPath, globalEnvName)
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}
	if globalConfigPath == "" {
		if werr := warnLayout(os.Stderr, config.DetectLayout()); werr != nil {
			// stderr is broken; fall back to stdout so the user at
			// least sees the nudge before continuing.
			fmt.Println(werr)
		}
	}
	return rootCfg
}

// warnLayout writes a single nudge line to w when the project layout
// suggests a migration is pending. Silent in the healthy cases
// (modern-only, or no config at all).
//
// Write errors are surfaced (not swallowed) so callers can treat a
// stderr failure as a real problem; in the wired-up call site we hand
// the error to fmt.Println which the runtime drops on the floor only
// after letting the OS report it.
func warnLayout(w io.Writer, layout config.Layout) error {
	var msg string
	switch {
	case layout.HasBoth():
		msg = "warning: both .ssd/ssd.yaml and ./ssd.yaml exist; .ssd/ssd.yaml is being used. Delete ./ssd.yaml to silence this warning."
	case layout.IsLegacyOnly():
		msg = "warning: using legacy ./ssd.yaml. Run `ssd migrate` to move it to .ssd/ssd.yaml."
	default:
		return nil
	}
	_, err := fmt.Fprintln(w, msg)
	return err
}

func loadConfig(serviceName string) (*config.RootConfig, *config.Config) {
	rootCfg := loadRootConfig()

	cfg, err := rootCfg.GetService(serviceName)
	if err != nil {
		fmt.Printf(errorFmt, err)
		if !rootCfg.IsSingleService() {
			fmt.Printf("Available services: %s\n", strings.Join(rootCfg.ListServices(), ", "))
		}
		os.Exit(1)
	}

	return rootCfg, cfg
}

func runDeploy(args []string) {
	if wantsHelp(args) {
		printDeployHelp()
		return
	}

	rootCfg := loadRootConfig()

	names := parseServiceList(args)

	if len(args) == 0 {
		names = rootCfg.ListServices()
		if len(names) == 0 {
			fmt.Println("Error: no services defined in ssd.yaml")
			os.Exit(1)
		}
		deployMany(rootCfg, names, true)
		return
	}

	if err := checkTargets(rootCfg, names); err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	if len(names) == 1 {
		if err := deployService(rootCfg, names[0]); err != nil {
			fmt.Printf("\nError: %v\n", err)
			os.Exit(1)
		}
		return
	}

	deployMany(rootCfg, names, false)
}

// Never widen a targeted deploy. Check the full dependency closure before
// entering either the single-service or the build-all-then-start path.
func checkTargets(root *config.RootConfig, named []string) error {
	if len(named) == 0 {
		return fmt.Errorf("empty service selection")
	}
	deps := sortedExcept(deploy.TransitiveDeps(named, root.Services), named)
	if len(deps) == 0 {
		return nil
	}
	cfg, err := root.GetService(named[0])
	if err != nil {
		return err
	}
	client := runtime.New(root.Runtime, cfg)
	if err := requireDeployed(root, cfg, client, deps); err != nil {
		return err
	}
	// A single deploy probes running dependencies after preflight. The
	// multi-service path skips those checks while building selected peers.
	if len(named) > 1 {
		var direct config.Dependencies
		for _, name := range named {
			if service := root.Services[name]; service != nil {
				direct = append(direct, service.DependsOn...)
			}
		}
		return deploy.CheckDependencies(context.Background(), client, deps, direct, root.Services)
	}
	return nil
}

func requireDeployed(root *config.RootConfig, cfg *config.Config, client remote.RemoteClient, deps []string) error {
	deployed, err := deployedServices(root, cfg, client)
	if err != nil {
		return fmt.Errorf("cannot verify deployed dependencies: %w", err)
	}
	for _, dep := range deps {
		if root.Services[dep] == nil {
			return fmt.Errorf("dependency %s is not configured", dep)
		}
		if !deployed[dep] {
			return fmt.Errorf("dependency %s is missing; deploy it explicitly", dep)
		}
	}
	return nil
}

func sortedExcept(all, exclude []string) []string {
	skip := make(map[string]bool, len(exclude))
	for _, e := range exclude {
		skip[e] = true
	}
	var out []string
	for _, a := range all {
		if !skip[a] {
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out
}

// parseServiceList flattens deploy args into a de-duplicated, ordered list of
// service names. Accepts comma-separated (`web,api`) and multi-arg
// (`web api`) forms, trims spaces, and drops empties.
func parseServiceList(args []string) []string {
	var names []string
	seen := make(map[string]struct{})
	for _, a := range args {
		for _, part := range strings.Split(a, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if _, dup := seen[part]; dup {
				continue
			}
			seen[part] = struct{}{}
			names = append(names, part)
		}
	}
	return names
}

// loadAllServices resolves every service in the config. The compose.yaml /
// manifests are regenerated from this complete set on every deploy, so a
// targeted subset deploy still keeps other services defined and lets their
// depends_on references resolve. Passing only the subset would shrink the
// manifest and break `docker compose config` validation.
func loadAllServices(rootCfg *config.RootConfig) (map[string]*config.Config, error) {
	all := make(map[string]*config.Config, len(rootCfg.Services))
	for _, name := range rootCfg.ListServices() {
		cfg, err := rootCfg.GetService(name)
		if err != nil {
			return nil, fmt.Errorf("loading service %s: %w", name, err)
		}
		if cfg.Name != name && rootCfg.Services[cfg.Name] != nil {
			return nil, fmt.Errorf("service %q cannot use sibling name %q", name, cfg.Name)
		}
		all[name] = cfg
	}
	return all, nil
}

// deployMany builds the requested services first, then starts each in
// dependency order using its configured strategy. `names` is the subset to
// build and start; the manifest is always regenerated from the full config
// (see loadAllServices) so other services survive. detectOrphansToo is set
// only for a full deploy (see runDeploy).
func deployMany(rootCfg *config.RootConfig, names []string, detectOrphansToo bool) {
	sort.Strings(names)

	fmt.Printf("Deploying services: %s\n\n", strings.Join(names, ", "))

	// Full config drives manifest generation; the subset drives build/start.
	allServices, err := loadAllServices(rootCfg)
	if err != nil {
		fmt.Printf("\nError: %v\n", err)
		os.Exit(1)
	}
	for _, name := range names {
		if _, ok := allServices[name]; !ok {
			fmt.Printf("\nError: service %q not found\n", name)
			fmt.Printf("Available services: %s\n", strings.Join(rootCfg.ListServices(), ", "))
			os.Exit(1)
		}
	}

	// Build/pull images for the targeted subset (BuildOnly mode). The full
	// config is passed so the regenerated manifest keeps every service.
	for i, name := range names {
		if err := deployServiceBuildOnly(rootCfg, name, allServices, names[i+1:]); err != nil {
			fmt.Printf("\nError building %s: %v\n", name, err)
			os.Exit(1)
		}
	}

	client := startServices(rootCfg, names, allServices)

	fmt.Println("\nAll services deployed successfully!")

	if detectOrphansToo {
		detectOrphans(rootCfg, allServices, client)
	}
}

// startServices starts the targeted subset using each service's strategy, in
// dependency order so a dependency (e.g. a DB a readiness probe needs) is
// Ready before the dependent starts. Alphabetical order would start the
// dependent first and deadlock on its rollout deadline.
//
// A failing post_deploy hook does not stop the remaining services from
// starting — they are independent deploys — but the command still exits
// non-zero once every service has been started.
func startServices(rootCfg *config.RootConfig, names []string, allServices map[string]*config.Config) remote.RemoteClient {
	fmt.Println("\n==> Starting all services...")
	var client remote.RemoteClient
	deploySet := make(map[string]*config.Config, len(names))
	for _, name := range names {
		deploySet[name] = allServices[name]
	}
	var hookFailed []string
	for _, name := range deploy.OrderByDependsOn(deploySet) {
		client = runtime.New(rootCfg.Runtime, allServices[name])
		if err := startAndClean(client, tagCleanerFor(rootCfg.Runtime, client), name, allServices[name]); err != nil {
			hookFailed = append(hookFailed, name)
		}
	}
	if len(hookFailed) > 0 {
		fmt.Printf("\nAll services deployed, but post_deploy failed for: %s\n", strings.Join(hookFailed, ", "))
		os.Exit(1)
	}
	return client
}

// startAndClean starts one service with its configured strategy, runs its
// post_deploy hooks, then prunes old image tags for it (warn-only). Exits on
// a start failure. A hook failure is printed and returned instead: the
// service is live by then, so the caller decides how to finish.
func startAndClean(client remote.RemoteClient, tagCleaner deploy.TagCleaner, name string, cfg *config.Config) error {
	strategy := cfg.DeployStrategy()
	fmt.Printf("    %s (strategy: %s)...\n", name, strategy)

	start := client.StartService
	verb := "starting"
	if strategy == "rollout" {
		start, verb = client.RolloutService, "rolling out"
	}
	if err := start(context.Background(), name); err != nil {
		fmt.Printf("\nError %s %s: %v\n", verb, name, err)
		os.Exit(1)
	}

	reporter := ui.New(os.Stdout)
	hookErr := deploy.PostDeploy(context.Background(), reporter, cfg)
	reporter.Close()
	if hookErr != nil {
		fmt.Printf("\nError: %v\n", hookErr)
	}

	// Post-deploy image cleanup per service (warn-only). Use a per-service
	// client so GetCurrentVersion parses the correct image tag.
	if cfg.IsPrebuilt() || cfg.RetainTags() <= 0 {
		return hookErr
	}
	version, err := client.GetCurrentVersion(context.Background())
	if err != nil || version <= 0 {
		fmt.Printf("    Warning: skipping cleanup for %s, cannot verify current version\n", name)
		return hookErr
	}
	if err := tagCleaner.PruneOldTags(context.Background(), cfg.ImageName(), cfg.RetainTags(), version); err != nil {
		fmt.Printf("    Warning: image cleanup failed for %s: %v\n", name, err)
	}
	return hookErr
}

func deployService(rootCfg *config.RootConfig, serviceName string) error {
	cfg, err := rootCfg.GetService(serviceName)
	if err != nil {
		if !rootCfg.IsSingleService() {
			return fmt.Errorf("%w\nAvailable services: %s", err, strings.Join(rootCfg.ListServices(), ", "))
		}
		return err
	}

	// Full config drives compose.yaml/manifest generation (keeps every
	// service defined so depends_on references resolve).
	allServices, err := loadAllServices(rootCfg)
	if err != nil {
		return err
	}

	client := runtime.New(rootCfg.Runtime, cfg)
	reporter := ui.New(os.Stdout)
	defer reporter.Close()
	opts := &deploy.Options{
		Reporter:    reporter,
		AllServices: allServices,
		Runtime:     rootCfg.Runtime,
		TagCleaner:  tagCleanerFor(rootCfg.Runtime, client),
	}

	return deploy.DeployWithClient(cfg, client, opts)
}

// deployedServices returns the set of service names currently deployed on the
// server for the given stack. A failed query is never an empty inventory.
func deployedServices(rootCfg *config.RootConfig, cfg *config.Config, client remote.RemoteClient) (map[string]bool, error) {
	var cmd string
	switch rootCfg.Runtime {
	case "k3s":
		namespace := filepath.Base(cfg.Stack)
		cmd = fmt.Sprintf("k3s kubectl get deployments -n %s -l managed-by=ssd -o jsonpath='{range .items[*]}{.metadata.name}{\"\\n\"}{end}' 2>/dev/null",
			shellescape.Quote(namespace))
	default: // compose
		cmd = fmt.Sprintf("cd %s && docker compose ps --all --format '{{.Service}}' 2>/dev/null",
			shellescape.Quote(cfg.StackPath()))
	}

	set := make(map[string]bool)
	output, err := client.SSH(context.Background(), cmd)
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(strings.TrimSpace(output), "\n") {
		if name = strings.TrimSpace(name); name != "" {
			set[name] = true
		}
	}
	return set, nil
}

func detectOrphans(rootCfg *config.RootConfig, allServices map[string]*config.Config, client remote.RemoteClient) {
	// Pick any config to get stack path
	var cfg *config.Config
	for _, c := range allServices {
		cfg = c
		break
	}
	if cfg == nil {
		return
	}

	deployed, err := deployedServices(rootCfg, cfg, client)
	if err != nil {
		fmt.Printf("Warning: unable to check for orphaned services: %v\n", err)
		return
	}
	var orphans []string
	for name := range deployed {
		if _, inConfig := allServices[name]; !inConfig {
			orphans = append(orphans, name)
		}
	}
	sort.Strings(orphans)

	if len(orphans) > 0 {
		fmt.Printf("\nWarning: %d orphaned services detected on server (not in ssd.yaml):\n", len(orphans))
		for _, name := range orphans {
			fmt.Printf("  - %s\n", name)
		}
		fmt.Println("\nRun \"ssd prune\" to remove them.")
	}
}

func printDeployHelp() {
	fmt.Print(`ssd deploy - Build and deploy services

Aliases: deploy, up, update

Usage:
  ssd deploy                      Deploy all services defined in ssd.yaml
  ssd deploy <service>            Deploy a single service
  ssd deploy <svc1,svc2>          Deploy a subset (comma-separated or space-separated)

Deploy named services, or all services if omitted.
Unselected dependencies must satisfy their conditions before builds.
Compose checks health and successful completion when configured.
K3s checks the Running phase. Name dependencies explicitly to bring them up.
A failure to read the existing manifest or preserve sibling versions stops the deploy.
For a new stack, explicitly select all locally built services.
Configured environment files are still uploaded for all services.
Dependency inventory may run before preflight. A failed preflight prevents
writes for that service.

Workflow:
  1. Reads ssd.yaml from the current directory
  2. Runs pre_deploy commands locally, then the require_clean check
  3. SSHs into the configured server
  4. Rsyncs the CONTENTS of 'context' to a temp directory on the server
     (skipped for pre-built images) — so 'dockerfile' is resolved relative to
     'context', not to the repo root
  5. Builds the Docker image on the server (or pulls if 'image' is set)
  6. Regenerates compose.yaml or manifests.yaml in the stack directory
  7. Starts the service using the configured deploy strategy
  8. Runs post_deploy commands locally
  9. Cleans up the temp directory

Local hooks (per service, or set at root level to apply to all):
  pre_deploy      List of shell commands run locally, in order, with the working
                  directory set to the build context. Any non-zero exit aborts
                  the deploy for that service.
  require_clean   true aborts the deploy when the build context has uncommitted
                  TRACKED changes (staged or unstaged, submodule pointers
                  included). Untracked files are fine. Default false, which
                  warns instead — deploys ship 'git archive HEAD', so
                  uncommitted work never reaches the server either way.

  pre_deploy runs BEFORE require_clean: hooks regenerate committed artifacts,
  the check then catches "you regenerated and did not commit". Neither applies
  to pre-built ('image:') services, which sync no build context.

  post_deploy     List of shell commands run locally, in order, with the working
                  directory set to the build context, AFTER the service has
                  been started or rolled out successfully. Use it for anything
                  that must see the new version live: a CDN cache purge, a
                  smoke test, a sitemap ping, a deploy notification. Runs for
                  pre-built ('image:') services too. A non-zero exit fails the
                  command (exit 1) even though the service IS deployed and
                  live — the error says so — because a silently failed purge
                  would leave a stale site behind a green deploy. In a
                  multi-service deploy the remaining services still start.

Build args (per service, via build_args in ssd.yaml):
  Passed to the builder as --build-arg KEY=VALUE. A value is either a literal
  or a reference to a value already stored on the server for that service:

    ${secret:KEY}   the service's secret store — the {service}-secret Secret on
                    k3s; on compose (which has no secret store) the service env
                    file, {service}.env
    ${env:KEY}      the service env file, {service}.env

  Set the referenced values first with 'ssd secret <svc> set KEY=VALUE' (k3s)
  or 'ssd env <svc> set KEY=VALUE'. A reference to a missing or empty key
  aborts the deploy before anything is built — never a silent empty value.

  Resolved values are never printed: progress output lists key names only,
  errors name keys only, 'ssd config' shows the reference unresolved, and the
  build output stream is masked. Not valid on pre-built ('image:') services.

  WARNING: --build-arg values are recorded in the image history on the server
  ('docker history'). For credentials use build_secrets instead.

Build secrets (per service, via build_secrets in ssd.yaml):
  Same map shape and same ${secret:} / ${env:} references as build_args, but
  delivered as BuildKit secret mounts (--secret id=KEY), so the value never
  enters an image layer or the image history. ssd writes each value to a
  private temp file on the server outside the build context (mode 600) and
  removes it however the build ends.

  The Dockerfile reads the mount instead of an ARG:

    RUN --mount=type=secret,id=MAXMIND_LICENSE_KEY \
        curl "...license_key=$(cat /run/secrets/MAXMIND_LICENSE_KEY)" -o db.tgz

  A key cannot appear in both build_args and build_secrets.

Deploy strategies (set via deploy.strategy in ssd.yaml):
  rollout   (default) Zero-downtime. Scales up new container, health-checks, removes old.
  recreate  In-place replacement via docker compose up --force-recreate. Brief downtime.

Examples:
  # Deploy a single service
  ssd deploy web

  # Deploy a subset (comma or space separated)
  ssd update web,api
  ssd up web api

  # Deploy all services (builds all images first, then starts)
  ssd deploy

  # ssd.yaml for building from source
  server: myserver
  services:
    web:
      dockerfile: ./Dockerfile
      domain: example.com
      port: 3000

  # ssd.yaml for a pre-built image (no build step)
  server: myserver
  services:
    mongo:
      image: mongo:7
      volumes:
        mongo-data: /data/db
      ports:
        - "27017:27017"

  # ssd.yaml with build args and build secrets
  server: myserver
  services:
    api:
      dockerfile: ./Dockerfile
      build_args:
        BUILD_CHANNEL: stable
      build_secrets:
        MAXMIND_ACCOUNT_ID: ${secret:MAXMIND_ACCOUNT_ID}
        MAXMIND_LICENSE_KEY: ${secret:MAXMIND_LICENSE_KEY}

  # ssd.yaml with deploy strategy
  server: myserver
  deploy:
    strategy: rollout
  services:
    web:
      dockerfile: ./Dockerfile
    worker:
      dockerfile: ./Dockerfile.worker
      deploy:
        strategy: recreate    # per-service override
`)
}
