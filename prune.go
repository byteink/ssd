package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"al.essio.dev/pkg/shellescape"

	"github.com/byteink/ssd/cleanup"
	"github.com/byteink/ssd/config"
	"github.com/byteink/ssd/remote"
	"github.com/byteink/ssd/runtime"
)

// pruneFlags captures the parsed state of `ssd prune` options.
// Zero value is invalid — use parsePruneFlags.
type pruneFlags struct {
	orphans    bool
	images     bool
	buildCache bool
	dangling   bool
	dryRun     bool
	keep       *int // override per-service retention when set
}

// parsePruneFlags parses the flag list for `ssd prune`.
// No args → orphan-only mode (preserves the historical behavior).
// --all expands to orphans + images + build-cache + dangling.
// --keep requires a non-negative integer.
func parsePruneFlags(args []string) (pruneFlags, error) {
	var f pruneFlags
	anySelector := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--dry-run":
			f.dryRun = true
		case "--images":
			f.images = true
			anySelector = true
		case "--build-cache":
			f.buildCache = true
			anySelector = true
		case "--dangling":
			f.dangling = true
			anySelector = true
		case "--all":
			f.orphans = true
			f.images = true
			f.buildCache = true
			f.dangling = true
			anySelector = true
		case "--keep":
			if i+1 >= len(args) {
				return pruneFlags{}, fmt.Errorf("--keep requires a value")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 0 {
				return pruneFlags{}, fmt.Errorf("--keep must be a non-negative integer, got %q", args[i+1])
			}
			f.keep = &n
			i++
		default:
			return pruneFlags{}, fmt.Errorf("unknown flag: %s", args[i])
		}
	}
	// No selector flags means "default": orphan services only.
	if !anySelector {
		f.orphans = true
	}
	return f, nil
}

func runPrune(args []string) {
	if wantsHelp(args) {
		printPruneHelp()
		return
	}

	flags, err := parsePruneFlags(args)
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	rootCfg := loadRootConfig()

	services := rootCfg.ListServices()
	if len(services) == 0 {
		fmt.Println("Error: no services defined in ssd.yaml")
		os.Exit(1)
	}

	// Get first service config for server connection
	cfg, err := rootCfg.GetService(services[0])
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	client := runtime.New(rootCfg.Runtime, cfg)
	ctx := context.Background()

	if flags.orphans {
		pruneOrphans(ctx, rootCfg, cfg, services, client, flags.dryRun)
	}
	if flags.images {
		pruneImages(ctx, rootCfg, services, flags.keep, flags.dryRun)
	}
	if flags.buildCache {
		pruneBuildCache(ctx, rootCfg.Runtime, client, flags.dryRun)
	}
	if flags.dangling {
		pruneDangling(ctx, rootCfg.Runtime, client, flags.dryRun)
	}
}

// pruneOrphans removes services running on the server that no longer
// exist in ssd.yaml. Extracted from runPrune unchanged to keep behavior
// identical for the no-flag case.
func pruneOrphans(ctx context.Context, rootCfg *config.RootConfig, cfg *config.Config, services []string, client remote.RemoteClient, dryRun bool) {
	configServices := make(map[string]bool, len(services))
	for _, s := range services {
		configServices[s] = true
	}

	var orphans []string
	switch rootCfg.Runtime {
	case "k3s":
		namespace := filepath.Base(cfg.Stack)
		cmd := fmt.Sprintf("k3s kubectl get deployments -n %s -l managed-by=ssd -o jsonpath='{range .items[*]}{.metadata.name}{\"\\n\"}{end}'",
			shellescape.Quote(namespace))
		output, err := client.SSH(ctx, cmd)
		if err == nil {
			for _, name := range strings.Split(strings.TrimSpace(output), "\n") {
				name = strings.TrimSpace(name)
				if name != "" && !configServices[name] {
					orphans = append(orphans, name)
				}
			}
		}
	default: // compose
		stackPath := cfg.StackPath()
		cmd := fmt.Sprintf("cd %s && docker compose ps --format '{{.Service}}' 2>/dev/null",
			shellescape.Quote(stackPath))
		output, err := client.SSH(ctx, cmd)
		if err == nil {
			for _, name := range strings.Split(strings.TrimSpace(output), "\n") {
				name = strings.TrimSpace(name)
				if name != "" && !configServices[name] {
					orphans = append(orphans, name)
				}
			}
		}
	}

	if len(orphans) == 0 {
		fmt.Println("Orphans: none.")
		return
	}

	fmt.Printf("Orphans (%d):\n", len(orphans))
	for _, name := range orphans {
		fmt.Printf("  - %s\n", name)
	}
	if dryRun {
		fmt.Println("(dry run — no changes made)")
		return
	}

	for _, name := range orphans {
		fmt.Printf("  Removing %s...\n", name)
		switch rootCfg.Runtime {
		case "k3s":
			namespace := filepath.Base(cfg.Stack)
			cmd := fmt.Sprintf("k3s kubectl delete deployment,service,ingress -n %s -l app=%s",
				shellescape.Quote(namespace),
				shellescape.Quote(name))
			if _, err := client.SSH(ctx, cmd); err != nil {
				fmt.Printf("    Warning: failed to remove %s: %v\n", name, err)
			}
		default: // compose
			stackPath := cfg.StackPath()
			cmd := fmt.Sprintf("cd %s && docker compose rm -sf %s",
				shellescape.Quote(stackPath),
				shellescape.Quote(name))
			if _, err := client.SSH(ctx, cmd); err != nil {
				fmt.Printf("    Warning: failed to remove %s: %v\n", name, err)
			}
		}

		// Remove env file
		envPath := filepath.Join(cfg.StackPath(), fmt.Sprintf("%s.env", name))
		rmCmd := fmt.Sprintf("rm -f %s", shellescape.Quote(envPath))
		_, _ = client.SSH(ctx, rmCmd)
	}
	fmt.Printf("Orphans: removed %d.\n", len(orphans))
}

// pruneImages removes old image tags per service, honoring retention
// config and the --keep override. Always iterates all services in
// ssd.yaml in sorted order for deterministic output.
func pruneImages(ctx context.Context, rootCfg *config.RootConfig, services []string, keepOverride *int, dryRun bool) {
	sort.Strings(services)
	total := 0
	for _, name := range services {
		cfg, err := rootCfg.GetService(name)
		if err != nil {
			fmt.Printf("  Warning: skip %s: %v\n", name, err)
			continue
		}
		if cfg.IsPrebuilt() {
			continue
		}

		keep := cfg.RetainTags()
		if keepOverride != nil {
			keep = *keepOverride
		}
		if keep <= 0 {
			continue
		}

		total += pruneServiceImages(ctx, rootCfg.Runtime, cfg, name, keep, dryRun)
	}

	if dryRun {
		return
	}
	fmt.Printf("Images: removed %d tag(s).\n", total)
}

func pruneServiceImages(ctx context.Context, rt string, cfg *config.Config, name string, keep int, dryRun bool) int {
	svcClient := runtime.New(rt, cfg)
	cleaner := cleanup.NewCleaner(rt, svcClient)
	tags, err := cleaner.ListTags(ctx, cfg.ImageName())
	if err != nil {
		fmt.Printf("  Warning: %s: list tags failed: %v\n", name, err)
		return 0
	}
	running, err := svcClient.GetCurrentVersion(ctx)
	if err != nil || running <= 0 {
		fmt.Printf("  Warning: skipping %s, cannot verify current version\n", name)
		return 0
	}
	old := cleanup.SelectOldTags(tags, keep, running)
	if len(old) == 0 {
		return 0
	}

	fmt.Printf("Images %s (keep=%d, running=%d): %d old tag(s)\n", name, keep, running, len(old))
	removed := 0
	for _, t := range old {
		ref := fmt.Sprintf("%s:%d", cfg.ImageName(), t.Numeric)
		fmt.Printf("  - %s\n", ref)
		if dryRun {
			continue
		}
		if err := cleaner.RemoveImage(ctx, ref); err != nil {
			fmt.Printf("    Warning: %v\n", err)
			continue
		}
		removed++
	}
	return removed
}

// pruneBuildCache invokes the runtime's build cache prune command.
func pruneBuildCache(ctx context.Context, rt string, client remote.RemoteClient, dryRun bool) {
	if dryRun {
		fmt.Println("Build cache: would prune entries older than 168h (dry run).")
		return
	}
	cleaner := cleanup.NewCleaner(rt, client)
	if err := cleaner.PruneBuildCache(ctx); err != nil {
		fmt.Printf("Build cache: warning: %v\n", err)
		return
	}
	fmt.Println("Build cache: pruned entries older than 168h.")
}

// pruneDangling removes unreferenced images from the runtime store.
func pruneDangling(ctx context.Context, rt string, client remote.RemoteClient, dryRun bool) {
	if dryRun {
		fmt.Println("Dangling: would remove unreferenced images (dry run).")
		return
	}
	cleaner := cleanup.NewCleaner(rt, client)
	if err := cleaner.PruneDangling(ctx); err != nil {
		fmt.Printf("Dangling: warning: %v\n", err)
		return
	}
	fmt.Println("Dangling: removed.")
}
