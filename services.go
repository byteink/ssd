package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"al.essio.dev/pkg/shellescape"

	"github.com/byteink/ssd/config"
	"github.com/byteink/ssd/deploy"
	"github.com/byteink/ssd/remote"
	"github.com/byteink/ssd/runtime"
	"github.com/byteink/ssd/runtime/k3s"
)

func runDown(args []string) {
	if wantsHelp(args) {
		printDownHelp()
		return
	}

	rootCfg := loadRootConfig()

	var services []string
	if len(args) == 0 {
		services = rootCfg.ListServices()
		sort.Strings(services)
	} else {
		services = []string{args[0]}
	}

	// Use first service to create client
	cfg, err := rootCfg.GetService(services[0])
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	client := runtime.New(rootCfg.Runtime, cfg)
	ctx := context.Background()

	for _, name := range services {
		svcCfg, err := rootCfg.GetService(name)
		if err != nil {
			fmt.Printf(errorFmt, err)
			os.Exit(1)
		}

		fmt.Printf("Stopping %s...\n", svcCfg.Name)

		switch rootCfg.Runtime {
		case "k3s":
			namespace := filepath.Base(svcCfg.Stack)
			cmd := fmt.Sprintf("k3s kubectl scale deployment/%s -n %s --replicas=0",
				shellescape.Quote(svcCfg.Name),
				shellescape.Quote(namespace))
			if _, err := client.SSH(ctx, cmd); err != nil {
				fmt.Printf("Error stopping %s: %v\n", svcCfg.Name, err)
				os.Exit(1)
			}
		default: // compose
			cmd := fmt.Sprintf("cd %s && docker compose stop %s",
				shellescape.Quote(svcCfg.StackPath()),
				shellescape.Quote(svcCfg.Name))
			if _, err := client.SSH(ctx, cmd); err != nil {
				fmt.Printf("Error stopping %s: %v\n", svcCfg.Name, err)
				os.Exit(1)
			}
		}
	}

	if len(services) == 1 {
		fmt.Printf("%s stopped.\n", services[0])
	} else {
		fmt.Println("All services stopped.")
	}
}

func runRm(args []string) {
	if wantsHelp(args) {
		printRmHelp()
		return
	}

	rootCfg := loadRootConfig()

	var services []string
	if len(args) == 0 {
		services = rootCfg.ListServices()
		sort.Strings(services)
	} else {
		services = []string{args[0]}
	}

	// Use first service for server info and client
	cfg, err := rootCfg.GetService(services[0])
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	client := runtime.New(rootCfg.Runtime, cfg)
	ctx := context.Background()

	// Refuse to remove running services
	var running []string
	for _, name := range services {
		ok, err := client.IsServiceRunning(ctx, name)
		if err == nil && ok {
			running = append(running, name)
		}
	}
	if len(running) > 0 {
		stackName := filepath.Base(cfg.Stack)
		if len(running) == 1 {
			fmt.Printf("Error: service '%s' is still running.\n", running[0])
			fmt.Printf("Run 'ssd down %s' first.\n", running[0])
		} else {
			fmt.Printf("Error: %d services are still running in stack '%s':\n", len(running), stackName)
			for _, name := range running {
				fmt.Printf("  - %s\n", name)
			}
			fmt.Printf("Run 'ssd down' to stop all services first.\n")
		}
		os.Exit(1)
	}

	// Warning
	if len(services) == 1 {
		fmt.Printf("\nWARNING: This will permanently remove '%s' from %s.\n", services[0], cfg.Server)
	} else {
		fmt.Printf("\nWARNING: This will permanently remove the entire stack from %s:\n", cfg.Server)
		for _, name := range services {
			fmt.Printf("  - %s\n", name)
		}
	}
	fmt.Printf("\nAll containers, env files, images, and related resources will be deleted.\n")
	fmt.Printf("This action cannot be undone.\n")
	fmt.Print("Continue? [y/N] ")

	reader := bufio.NewReader(os.Stdin)
	input, err := reader.ReadString('\n')
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}
	if strings.ToLower(strings.TrimSpace(input)) != "y" {
		fmt.Println("Aborted.")
		return
	}

	for _, name := range services {
		svcCfg, err := rootCfg.GetService(name)
		if err != nil {
			fmt.Printf(errorFmt, err)
			os.Exit(1)
		}
		rmService(rootCfg, svcCfg, client, ctx)
	}

	// Remove stack directory if removing all services
	if len(args) == 0 {
		fmt.Printf("Removing stack directory %s...\n", cfg.StackPath())
		cmd := fmt.Sprintf("rm -rf %s", shellescape.Quote(cfg.StackPath()))
		_, _ = client.SSH(ctx, cmd)
	}

	if len(services) == 1 {
		fmt.Printf("\n%s removed.\n", services[0])
	} else {
		fmt.Println("\nAll services removed.")
	}
}

func rmService(rootCfg *config.RootConfig, cfg *config.Config, client remote.RemoteClient, ctx context.Context) {
	fmt.Printf("Removing %s...\n", cfg.Name)

	switch rootCfg.Runtime {
	case "k3s":
		namespace := filepath.Base(cfg.Stack)
		cmd := fmt.Sprintf("k3s kubectl delete deployment,service,ingress,configmap -n %s -l app=%s --ignore-not-found",
			shellescape.Quote(namespace),
			shellescape.Quote(cfg.Name))
		if _, err := client.SSH(ctx, cmd); err != nil {
			fmt.Printf("  Warning: failed to delete resources: %v\n", err)
		}
		cmd = fmt.Sprintf("nerdctl --namespace k8s.io rmi %s 2>/dev/null || true",
			shellescape.Quote(cfg.ImageName()))
		_, _ = client.SSH(ctx, cmd)

	default: // compose
		cmd := fmt.Sprintf("cd %s && docker compose rm -sf %s",
			shellescape.Quote(cfg.StackPath()),
			shellescape.Quote(cfg.Name))
		if _, err := client.SSH(ctx, cmd); err != nil {
			fmt.Printf("  Warning: failed to remove container: %v\n", err)
		}
		cmd = fmt.Sprintf("docker rmi %s 2>/dev/null || true",
			shellescape.Quote(cfg.ImageName()))
		_, _ = client.SSH(ctx, cmd)
	}

	// Remove env file
	envPath := filepath.Join(cfg.StackPath(), fmt.Sprintf("%s.env", cfg.Name))
	rmCmd := fmt.Sprintf("rm -f %s", shellescape.Quote(envPath))
	_, _ = client.SSH(ctx, rmCmd)
}

func runRestart(args []string) {
	if wantsHelp(args) {
		printRestartHelp()
		return
	}

	serviceName := ""
	if len(args) > 0 {
		serviceName = args[0]
	}

	rootCfg, cfg := loadConfig(serviceName)

	fmt.Printf("Restarting %s on %s...\n\n", cfg.Name, cfg.Server)

	client := runtime.New(rootCfg.Runtime, cfg)
	if err := deploy.RestartWithClient(cfg, client, &deploy.Options{Output: os.Stdout, Runtime: rootCfg.Runtime}); err != nil {
		fmt.Printf("\nError: %v\n", err)
		os.Exit(1)
	}
}

func runRollback(args []string) {
	if wantsHelp(args) {
		printRollbackHelp()
		return
	}

	serviceName := ""
	if len(args) > 0 {
		serviceName = args[0]
	}

	rootCfg, cfg := loadConfig(serviceName)

	fmt.Printf("Rolling back %s on %s...\n\n", cfg.Name, cfg.Server)

	client := runtime.New(rootCfg.Runtime, cfg)
	if err := deploy.RollbackWithClient(cfg, client, &deploy.Options{Output: os.Stdout, Runtime: rootCfg.Runtime}); err != nil {
		fmt.Printf("\nError: %v\n", err)
		os.Exit(1)
	}
}

func runStatus(args []string) {
	if wantsHelp(args) {
		printStatusHelp()
		return
	}

	serviceName := ""
	if len(args) > 0 {
		serviceName = args[0]
	}

	rootCfg := loadRootConfig()

	// Every service config carries the same server and stack, which is all the
	// query needs — a named service only narrows the rows. With no name, borrow
	// the first service's config to reach the stack.
	cfgName := serviceName
	if cfgName == "" {
		services := rootCfg.ListServices()
		if len(services) == 0 {
			fmt.Println("Error: no services defined in ssd.yaml")
			os.Exit(1)
		}
		cfgName = services[0]
	}

	cfg, err := rootCfg.GetService(cfgName)
	if err != nil {
		fmt.Printf(errorFmt, err)
		fmt.Printf("Available services: %s\n", strings.Join(rootCfg.ListServices(), ", "))
		os.Exit(1)
	}

	rows, err := runtime.NewStatus(rootCfg.Runtime, cfg).GetStatus(context.Background(), serviceName)
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	fmt.Printf("%s on %s\n\n", filepath.Base(cfg.StackPath()), cfg.Server)
	if err := renderStatus(os.Stdout, rows); err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}
}

// renderStatus prints the status rows as an aligned table. The PORTS column is
// dropped when no service publishes a port (the norm on k3s, where traffic
// arrives through the Ingress) to keep the table narrow.
func renderStatus(w io.Writer, rows []remote.ServiceStatus) error {
	if len(rows) == 0 {
		_, err := fmt.Fprintln(w, "No services running")
		return err
	}

	showPorts := false
	for _, r := range rows {
		if r.Ports != "" {
			showPorts = true
			break
		}
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if err := writeStatusRow(tw, showPorts, "SERVICE", "STATUS", "UPTIME", "VERSION", "PORTS"); err != nil {
		return err
	}
	for _, r := range rows {
		state := r.State
		if r.Health != "" {
			state = fmt.Sprintf("%s (%s)", r.State, r.Health)
		}
		ports := r.Ports
		if ports == "" {
			ports = "-"
		}
		if err := writeStatusRow(tw, showPorts, r.Service, state, r.Uptime, r.Version, ports); err != nil {
			return err
		}
	}

	return tw.Flush()
}

// writeStatusRow emits one tab-separated row, without a trailing tab so the
// last column is not padded.
func writeStatusRow(w io.Writer, showPorts bool, service, state, uptime, version, ports string) error {
	cells := []string{service, state, uptime, version}
	if showPorts {
		cells = append(cells, ports)
	}
	_, err := fmt.Fprintln(w, strings.Join(cells, "\t"))
	return err
}

func runLogs(args []string) {
	if wantsHelp(args) {
		printLogsHelp()
		return
	}

	serviceName := ""
	follow := false
	tail := 100

	for _, arg := range args {
		if arg == "-f" || arg == "--follow" {
			follow = true
		} else if !strings.HasPrefix(arg, "-") {
			serviceName = arg
		}
	}

	rootCfg, cfg := loadConfig(serviceName)
	client := runtime.New(rootCfg.Runtime, cfg)

	if err := client.GetLogs(context.Background(), follow, tail); err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}
}

func runConfig(args []string) {
	if wantsHelp(args) {
		printConfigHelp()
		return
	}

	serviceName := ""
	if len(args) > 0 {
		serviceName = args[0]
	}

	rootCfg := loadRootConfig()

	// If multi-service and no service specified, show all
	if !rootCfg.IsSingleService() && serviceName == "" {
		fmt.Println("Services:")
		if err := printAllConfigs(os.Stdout, rootCfg); err != nil {
			os.Exit(1)
		}
		return
	}

	cfg, err := rootCfg.GetService(serviceName)
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	fmt.Println("Configuration:")
	printConfig(os.Stdout, cfg, "  ")
}

func runEnv(args []string) {
	if wantsHelp(args) || len(args) < 2 {
		printEnvHelp()
		if !wantsHelp(args) && len(args) < 2 {
			os.Exit(1)
		}
		return
	}
	service := args[0]
	action := args[1]

	switch action {
	case "set":
		runEnvSet(service, args[2:])
	case "list":
		runEnvList(service, args[2:])
	case "rm":
		runEnvRm(service, args[2:])
	default:
		fmt.Printf("Unknown action: %s\n", action)
		fmt.Println("Usage: ssd env <service> <set|list|rm> [...]")
		os.Exit(1)
	}
}

func runEnvSet(service string, args []string) {
	if len(args) == 0 {
		fmt.Println("Usage: ssd env <service> set KEY=VALUE")
		os.Exit(1)
	}

	arg := args[0]
	parts := strings.SplitN(arg, "=", 2)
	if len(parts) != 2 {
		fmt.Printf("Error: Invalid format. Expected KEY=VALUE, got: %s\n", arg)
		os.Exit(1)
	}

	key := parts[0]
	value := parts[1]

	if key == "" {
		fmt.Println("Error: KEY cannot be empty")
		os.Exit(1)
	}

	rootCfg, cfg := loadConfig(service)
	client := runtime.New(rootCfg.Runtime, cfg)

	if err := client.SetEnvVar(context.Background(), service, key, value); err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	fmt.Printf("Set %s=%s for service %s\n", key, value, service)
}

func runEnvList(service string, args []string) {
	rootCfg, cfg := loadConfig(service)
	client := runtime.New(rootCfg.Runtime, cfg)

	content, err := client.GetEnvFile(context.Background(), service)
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	if content == "" || strings.TrimSpace(content) == "" {
		fmt.Println("No environment variables set")
		return
	}

	fmt.Print(content)
}

func runEnvRm(service string, args []string) {
	if len(args) == 0 {
		fmt.Println("Usage: ssd env <service> rm KEY")
		os.Exit(1)
	}

	key := args[0]

	rootCfg, cfg := loadConfig(service)
	client := runtime.New(rootCfg.Runtime, cfg)

	if err := client.RemoveEnvVar(context.Background(), service, key); err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	fmt.Printf("Removed %s from service %s\n", key, service)
}

// scaleCommand builds the runtime-specific scale command for SSH execution.
// Pure function for testability.
func scaleCommand(rt string, cfg *config.Config, count int) string {
	if rt == "k3s" {
		namespace := filepath.Base(cfg.Stack)
		return fmt.Sprintf("k3s kubectl scale deployment/%s -n %s --replicas=%d",
			shellescape.Quote(cfg.Name),
			shellescape.Quote(namespace),
			count)
	}
	return fmt.Sprintf("cd %s && docker compose up -d --scale %s=%d --no-recreate",
		shellescape.Quote(cfg.StackPath()),
		shellescape.Quote(cfg.Name),
		count)
}

// runScale performs a live scale of a service. Does NOT modify ssd.yaml
// (matches the kubectl scale contract).
func runScale(args []string) {
	if wantsHelp(args) {
		printScaleHelp()
		return
	}
	if len(args) < 2 {
		fmt.Println("Usage: ssd scale <service> <count>")
		os.Exit(1)
	}
	serviceName := args[0]
	count, err := strconv.Atoi(args[1])
	if err != nil || count < 0 {
		fmt.Printf("Error: invalid replica count %q (must be a non-negative integer)\n", args[1])
		os.Exit(1)
	}

	rootCfg, cfg := loadConfig(serviceName)
	client := runtime.New(rootCfg.Runtime, cfg)
	ctx := context.Background()

	cmd := scaleCommand(rootCfg.Runtime, cfg, count)

	if _, err := client.SSH(ctx, cmd); err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}
	fmt.Printf("Scaled %s to %d replica(s)\n", cfg.Name, count)
}

func runSecret(args []string) {
	if wantsHelp(args) || len(args) < 2 {
		printSecretHelp()
		if !wantsHelp(args) && len(args) < 2 {
			os.Exit(1)
		}
		return
	}

	service := args[0]
	action := args[1]

	rootCfg := loadRootConfig()

	if rootCfg.Runtime != "k3s" {
		fmt.Println("Error: secrets require runtime: k3s. Use \"ssd env\" for compose runtime.")
		os.Exit(1)
	}

	cfg, err := rootCfg.GetService(service)
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	client := k3s.NewClient(cfg)

	switch action {
	case "set":
		if len(args) < 3 {
			fmt.Println("Usage: ssd secret <service> set KEY=VALUE")
			os.Exit(1)
		}
		parts := strings.SplitN(args[2], "=", 2)
		if len(parts) != 2 || parts[0] == "" {
			fmt.Printf("Error: Invalid format. Expected KEY=VALUE, got: %s\n", args[2])
			os.Exit(1)
		}
		if err := client.SetSecret(context.Background(), service, parts[0], parts[1]); err != nil {
			fmt.Printf(errorFmt, err)
			os.Exit(1)
		}
		fmt.Printf("Set secret %s for service %s\n", parts[0], service)
	case "list":
		output, err := client.ListSecrets(context.Background(), service)
		if err != nil {
			fmt.Printf(errorFmt, err)
			os.Exit(1)
		}
		keys := secretKeys(output)
		if len(keys) == 0 {
			deployed, err := client.NamespaceExists(context.Background())
			if err != nil {
				fmt.Printf(errorFmt, err)
				os.Exit(1)
			}
			fmt.Println(noSecretsMessage(service, client.Namespace(), deployed))
			return
		}
		for _, key := range keys {
			fmt.Println(key)
		}
	case "rm":
		if len(args) < 3 {
			fmt.Println("Usage: ssd secret <service> rm KEY")
			os.Exit(1)
		}
		if err := client.RemoveSecret(context.Background(), service, args[2]); err != nil {
			fmt.Printf(errorFmt, err)
			os.Exit(1)
		}
		fmt.Printf("Removed secret %s from service %s\n", args[2], service)
	default:
		fmt.Printf("Unknown action: %s\n", action)
		fmt.Println("Usage: ssd secret <service> <set|list|rm> [...]")
		os.Exit(1)
	}
}

// secretKeys extracts the key names from ListSecrets' KEY=VALUE lines.
// Values are deliberately dropped: `ssd secret list` is an inventory, and a
// secret printed to a terminal ends up in scrollback and shell history.
func secretKeys(content string) []string {
	var keys []string
	for _, line := range strings.Split(content, "\n") {
		key, _, found := strings.Cut(strings.TrimSpace(line), "=")
		if found && key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

// noSecretsMessage explains an empty secret list. The two states need
// different actions: an absent namespace means nothing has been deployed yet
// (and `ssd secret set` will create it), not that the secret was lost.
func noSecretsMessage(service, namespace string, namespaceExists bool) string {
	if !namespaceExists {
		return fmt.Sprintf("No secrets set for %s (stack not deployed yet: namespace %q does not exist)", service, namespace)
	}
	return fmt.Sprintf("No secrets set for %s", service)
}
