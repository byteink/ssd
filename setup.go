package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/byteink/ssd/completion"
	"github.com/byteink/ssd/config"
	"github.com/byteink/ssd/provision"
	"github.com/byteink/ssd/scaffold"
)

func runProvision(args []string) {
	if wantsHelp(args) {
		printProvisionHelp()
		return
	}

	// Handle subcommands
	if len(args) > 0 && args[0] == "check" {
		runProvisionCheck(args[1:])
		return
	}

	var server, email, rt string

	// Parse flags
	i := 0
	for i < len(args) {
		switch args[i] {
		case "--server":
			if i+1 >= len(args) {
				fmt.Println("Error: --server requires a value")
				os.Exit(1)
			}
			server = args[i+1]
			i += 2
		case "--email":
			if i+1 >= len(args) {
				fmt.Println("Error: --email requires a value")
				os.Exit(1)
			}
			email = args[i+1]
			i += 2
		case "--runtime":
			if i+1 >= len(args) {
				fmt.Println("Error: --runtime requires a value")
				os.Exit(1)
			}
			rt = args[i+1]
			i += 2
		default:
			fmt.Printf("Error: Unknown flag: %s\n", args[i])
			fmt.Println("Usage: ssd provision [--server SERVER] [--email EMAIL] [--runtime RUNTIME]")
			os.Exit(1)
		}
	}

	// Try to get server and runtime from config if not specified
	if server == "" || rt == "" {
		rootCfg, _, err := config.Resolve(globalConfigPath, globalEnvName)
		if err == nil {
			if server == "" && rootCfg.Server != "" {
				server = rootCfg.Server
			}
			if rt == "" {
				rt = rootCfg.Runtime
			}
		}
	}
	if rt == "" {
		rt = "compose"
	}

	if server == "" {
		fmt.Println("Error: server not specified and not found in config")
		fmt.Println("Usage: ssd provision --server SERVER [--email EMAIL]")
		os.Exit(1)
	}

	// If no email flag, prompt user
	if email == "" {
		fmt.Print("Enter email for Let's Encrypt: ")
		reader := bufio.NewReader(os.Stdin)
		input, err := reader.ReadString('\n')
		if err != nil {
			fmt.Printf("Error reading email: %v\n", err)
			os.Exit(1)
		}
		email = strings.TrimSpace(input)
		if email == "" {
			fmt.Println("Error: email cannot be empty")
			os.Exit(1)
		}
	}

	fmt.Printf("Provisioning server %s (runtime: %s) with email %s...\n\n", server, rt, email)

	var provErr error
	switch rt {
	case "k3s":
		provErr = provision.ProvisionK3s(server, email)
	default:
		provErr = provision.Provision(server, email)
	}
	if provErr != nil {
		fmt.Printf("\nError: %v\n", provErr)
		os.Exit(1)
	}

	fmt.Println("\nProvisioning completed successfully!")
}

func runProvisionCheck(args []string) {
	if wantsHelp(args) {
		printProvisionCheckHelp()
		return
	}

	var server, rt string

	i := 0
	for i < len(args) {
		switch args[i] {
		case "--server":
			if i+1 >= len(args) {
				fmt.Println("Error: --server requires a value")
				os.Exit(1)
			}
			server = args[i+1]
			i += 2
		case "--runtime":
			if i+1 >= len(args) {
				fmt.Println("Error: --runtime requires a value")
				os.Exit(1)
			}
			rt = args[i+1]
			i += 2
		default:
			fmt.Printf("Error: Unknown flag: %s\n", args[i])
			fmt.Println("Usage: ssd provision check [--server SERVER] [--runtime RUNTIME]")
			os.Exit(1)
		}
	}

	if server == "" || rt == "" {
		rootCfg, _, err := config.Resolve(globalConfigPath, globalEnvName)
		if err == nil {
			if server == "" && rootCfg.Server != "" {
				server = rootCfg.Server
			}
			if rt == "" {
				rt = rootCfg.Runtime
			}
		}
	}
	if rt == "" {
		rt = "compose"
	}

	if server == "" {
		fmt.Println("Error: server not specified and not found in config")
		fmt.Println("Usage: ssd provision check [--server SERVER]")
		os.Exit(1)
	}

	fmt.Printf("Checking server %s (runtime: %s)...\n\n", server, rt)

	var results []provision.CheckResult
	var err error
	switch rt {
	case "k3s":
		results, err = provision.CheckK3s(server)
	default:
		results, err = provision.Check(server)
	}
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	hasFail := false
	hasWarn := false
	for _, r := range results {
		var label string
		switch r.Status {
		case provision.StatusOK:
			label = "OK"
		case provision.StatusWarn:
			label = "WARN"
			hasWarn = true
		default:
			label = "FAIL"
			hasFail = true
		}
		fmt.Printf("  %-22s %-4s  %s\n", r.Name, label, r.Message)
	}

	fmt.Println()
	if hasFail {
		fmt.Println("Server is not ready. Run 'ssd provision' to set up missing components.")
		os.Exit(1)
	}
	if hasWarn {
		fmt.Println("Server is ready for ssd deployments.")
		fmt.Println("Traefik is not configured — domain routing will not work.")
	} else {
		fmt.Println("Server is ready for ssd deployments.")
	}
}

func skillDir() string {
	exe, err := os.Executable()
	if err != nil {
		fmt.Printf("Error: cannot resolve executable path: %v\n", err)
		os.Exit(1)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		fmt.Printf("Error: cannot resolve symlinks: %v\n", err)
		os.Exit(1)
	}
	return filepath.Join(filepath.Dir(exe), "..", "share", "ssd", "skill")
}

func runSkill(args []string) {
	if wantsHelp(args) {
		printSkillHelp()
		return
	}

	var targetDir string

	i := 0
	for i < len(args) {
		switch args[i] {
		case "--path":
			if i+1 >= len(args) {
				fmt.Println("Error: --path requires a value")
				os.Exit(1)
			}
			targetDir = args[i+1]
			i += 2
		default:
			fmt.Printf("Error: unknown flag: %s\n", args[i])
			os.Exit(1)
		}
	}

	src := skillDir()

	// Verify skill dir exists
	if _, err := os.Stat(filepath.Join(src, "SKILL.md")); err != nil {
		fmt.Printf("Error: skill directory not found at %s\n", src)
		fmt.Println("This may happen if ssd was not installed via brew.")
		os.Exit(1)
	}

	if targetDir == "" {
		// Prompt user to pick agent
		fmt.Println("Select your coding agent:")
		fmt.Println("  1) Claude Code (~/.claude/skills/ssd)")
		fmt.Println("  2) Custom path")
		fmt.Print("Choice [1]: ")

		reader := bufio.NewReader(os.Stdin)
		input, _ := reader.ReadString('\n')
		choice := strings.TrimSpace(input)

		switch choice {
		case "", "1":
			home, err := os.UserHomeDir()
			if err != nil {
				fmt.Printf(errorFmt, err)
				os.Exit(1)
			}
			targetDir = filepath.Join(home, ".claude", "skills", "ssd")
		case "2":
			fmt.Print("Enter path: ")
			input, _ = reader.ReadString('\n')
			targetDir = strings.TrimSpace(input)
			if targetDir == "" {
				fmt.Println("Error: path cannot be empty")
				os.Exit(1)
			}
		default:
			fmt.Println("Error: invalid choice")
			os.Exit(1)
		}
	}

	// Remove existing symlink or directory
	if info, err := os.Lstat(targetDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(targetDir); err != nil {
				fmt.Printf("Error: failed to remove existing symlink: %v\n", err)
				os.Exit(1)
			}
		} else {
			fmt.Printf("Error: %s already exists and is not a symlink\n", targetDir)
			os.Exit(1)
		}
	}

	// Ensure parent directory exists
	if err := os.MkdirAll(filepath.Dir(targetDir), 0755); err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	if err := os.Symlink(src, targetDir); err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	fmt.Printf("Linked %s -> %s\n", targetDir, src)
}

func runInit(args []string) {
	if wantsHelp(args) {
		printInitHelp()
		return
	}

	opts := scaffold.Options{}

	// Parse flags
	i := 0
	for i < len(args) {
		switch args[i] {
		case "-s", "--server":
			if i+1 >= len(args) {
				fmt.Println("Error: --server requires a value")
				os.Exit(1)
			}
			opts.Server = args[i+1]
			i += 2
		case "--stack":
			if i+1 >= len(args) {
				fmt.Println("Error: --stack requires a value")
				os.Exit(1)
			}
			opts.Stack = args[i+1]
			i += 2
		case "--service":
			if i+1 >= len(args) {
				fmt.Println("Error: --service requires a value")
				os.Exit(1)
			}
			opts.Service = args[i+1]
			i += 2
		case "-d", "--domain":
			if i+1 >= len(args) {
				fmt.Println("Error: --domain requires a value")
				os.Exit(1)
			}
			opts.Domain = args[i+1]
			i += 2
		case "--path":
			if i+1 >= len(args) {
				fmt.Println("Error: --path requires a value")
				os.Exit(1)
			}
			opts.Path = args[i+1]
			i += 2
		case "-p", "--port":
			if i+1 >= len(args) {
				fmt.Println("Error: --port requires a value")
				os.Exit(1)
			}
			port, err := strconv.Atoi(args[i+1])
			if err != nil {
				fmt.Printf("Error: invalid port: %s\n", args[i+1])
				os.Exit(1)
			}
			opts.Port = port
			i += 2
		case "-r", "--runtime":
			if i+1 >= len(args) {
				fmt.Println("Error: --runtime requires a value")
				os.Exit(1)
			}
			opts.Runtime = args[i+1]
			i += 2
		case "-f", "--force":
			opts.Force = true
			i++
		default:
			fmt.Printf("Error: Unknown flag: %s\n", args[i])
			printInitHelp()
			os.Exit(1)
		}
	}

	// Interactive mode if no server specified
	if opts.Server == "" {
		reader := bufio.NewReader(os.Stdin)

		if opts.Runtime == "" {
			fmt.Print("Runtime (compose/k3s) [compose]: ")
			rt, _ := reader.ReadString('\n')
			opts.Runtime = strings.TrimSpace(rt)
		}

		fmt.Print("Server (SSH host): ")
		server, _ := reader.ReadString('\n')
		opts.Server = strings.TrimSpace(server)

		fmt.Print("Stack path (e.g., /dockge/stacks/myapp) [optional]: ")
		stack, _ := reader.ReadString('\n')
		opts.Stack = strings.TrimSpace(stack)

		fmt.Print("Service name [app]: ")
		service, _ := reader.ReadString('\n')
		opts.Service = strings.TrimSpace(service)

		fmt.Print("Domain (e.g., myapp.example.com) [optional]: ")
		domain, _ := reader.ReadString('\n')
		opts.Domain = strings.TrimSpace(domain)

		fmt.Print("Path prefix (e.g., /api) [optional]: ")
		path, _ := reader.ReadString('\n')
		opts.Path = strings.TrimSpace(path)

		fmt.Print("Port [optional]: ")
		portStr, _ := reader.ReadString('\n')
		portStr = strings.TrimSpace(portStr)
		if portStr != "" {
			port, err := strconv.Atoi(portStr)
			if err != nil {
				fmt.Printf("Error: invalid port: %s\n", portStr)
				os.Exit(1)
			}
			opts.Port = port
		}
	}

	// Validate
	if err := scaffold.Validate(opts); err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	// Get current directory
	dir, err := os.Getwd()
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	// Write file
	target := scaffold.TargetPath(dir)
	if err := scaffold.WriteFile(dir, opts); err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	rel, err := filepath.Rel(dir, target)
	if err != nil {
		rel = target
	}
	fmt.Printf("Created %s\n", rel)
	fmt.Println()
	fmt.Println("Next steps:")
	fmt.Printf("  1. Edit %s to configure your service\n", rel)
	fmt.Println("  2. Ensure you have a Dockerfile in your project")
	fmt.Println("  3. Run: ssd deploy app")
}

func printSkillHelp() {
	fmt.Print(`ssd skill - Install the ssd skill for your coding agent

Usage:
  ssd skill                       Interactive mode (prompts for agent selection)
  ssd skill --path <dir>          Symlink skill directory to a custom path

Creates a symlink from your agent's skill directory to the ssd skill files.
The skill auto-updates whenever ssd is upgraded.

Supported agents:
  Claude Code                     ~/.claude/skills/ssd

Examples:
  ssd skill
  ssd skill --path ~/.claude/skills/ssd
`)
}

// runMigrate moves a legacy ./ssd.yaml into .ssd/ssd.yaml and seeds
// .ssd/.gitignore. Idempotent in the safe direction: refuses if the
// modern file already exists so we never silently clobber.
func runMigrate(args []string) {
	if wantsHelp(args) {
		printMigrateHelp()
		return
	}
	if len(args) > 0 {
		fmt.Printf("Error: unexpected argument: %s\n", args[0])
		printMigrateHelp()
		os.Exit(1)
	}

	dir, err := os.Getwd()
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	target, err := scaffold.MigrateLegacy(dir)
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}

	rel, err := filepath.Rel(dir, target)
	if err != nil {
		rel = target
	}
	fmt.Printf("Moved ssd.yaml -> %s\n", rel)
	fmt.Println("Created .ssd/.gitignore")
}

func printMigrateHelp() {
	fmt.Print(`ssd migrate - Move ./ssd.yaml into .ssd/ssd.yaml

Usage:
  ssd migrate

Moves a legacy ./ssd.yaml into the modern .ssd/ssd.yaml layout and
creates .ssd/.gitignore so generated artifacts (.cache/) stay out of
version control.

Refuses to run if .ssd/ssd.yaml already exists or if there is no
legacy ./ssd.yaml to migrate.
`)
}

// runCompletion implements `ssd completion` — installs (or prints)
// the shell completion script for the user's shell.
func runCompletion(args []string) {
	if wantsHelp(args) {
		printCompletionHelp()
		return
	}
	if len(args) == 0 {
		printCompletionHelp()
		return
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "bash", "zsh", "fish":
		printCompletionScript(sub)
	case "install":
		runCompletionInstall(rest)
	default:
		fmt.Printf("Error: unknown completion subcommand: %s\n", sub)
		printCompletionHelp()
		os.Exit(1)
	}
}

func printCompletionScript(shell string) {
	script, err := completion.Script(shell)
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}
	fmt.Print(script)
}

func runCompletionInstall(args []string) {
	shell := parseShellFlag(args)
	if shell == "" {
		shell = completion.DetectShell()
	}
	if shell == "" {
		fmt.Println("Error: cannot auto-detect shell; pass --shell bash|zsh|fish")
		os.Exit(1)
	}
	path, err := completion.Install(shell)
	if err != nil {
		fmt.Printf(errorFmt, err)
		os.Exit(1)
	}
	fmt.Printf("Installed %s completion: %s\n", shell, path)
	if hint := completion.ActivationHint(shell, path); hint != "" {
		fmt.Println(hint)
	}
}

// parseShellFlag extracts the value of --shell from args. Exits on
// malformed input or unknown arguments. Returns "" when --shell was
// not provided.
func parseShellFlag(args []string) string {
	var shell string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--shell":
			if i+1 >= len(args) {
				fmt.Println("Error: --shell requires a value")
				os.Exit(1)
			}
			shell = args[i+1]
			i++
		case strings.HasPrefix(a, "--shell="):
			shell = strings.TrimPrefix(a, "--shell=")
		default:
			fmt.Printf("Error: unknown argument: %s\n", a)
			os.Exit(1)
		}
	}
	return shell
}

// runComplete implements the hidden `ssd __complete` helper invoked
// by the shell completion scripts on every TAB. args holds the tokens
// the user has already typed (excluding the binary name and the
// partial word at the cursor). It must never exit non-zero — that
// would surface as a beep / error in the user's shell.
func runComplete(args []string) {
	services := completionServices()
	completion.Complete(args, services)
}

// completionServices returns the list of services defined in
// ssd.yaml, honoring --config / --env if they appear in args. Any
// load error collapses to an empty list: completion is best-effort,
// never noisy.
func completionServices() []string {
	// Reuse extractGlobalFlags to honor --config / --env that the
	// user already typed on the line being completed.
	if _, err := extractGlobalFlags(os.Args[2:]); err != nil {
		return nil
	}
	rootCfg, _, err := config.Resolve(globalConfigPath, globalEnvName)
	if err != nil {
		return nil
	}
	return rootCfg.ListServices()
}

func printCompletionHelp() {
	fmt.Print(`ssd completion - Generate shell completion script

Usage:
  ssd completion install [--shell bash|zsh|fish]
  ssd completion bash|zsh|fish

Subcommands:
  install                         Write the completion script to the conventional
                                  per-user location for the detected shell.
                                  Pass --shell to override auto-detection.
  bash|zsh|fish                   Print the completion script to stdout.

Install locations:
  bash    ~/.local/share/bash-completion/completions/ssd
  zsh     ~/.zsh/completions/_ssd        (add the dir to fpath in .zshrc)
  fish    ~/.config/fish/completions/ssd.fish

Examples:
  ssd completion install                  # auto-detect from $SHELL
  ssd completion install --shell zsh
  ssd completion bash > /etc/bash_completion.d/ssd
`)
}

func printInitHelp() {
	fmt.Print(`ssd init - Create an ssd.yaml configuration file

Usage:
  ssd init                        Interactive mode (prompts for each field)
  ssd init [flags]                Non-interactive mode

Output layout:
  Fresh project:                  .ssd/ssd.yaml (preferred, repo-clean)
  Project with existing ssd.yaml: ssd.yaml (legacy, kept as-is)

A .gitignore is created in .ssd/ to keep generated artifacts (.cache/)
out of version control.

Flags:
  -s, --server STRING             SSH host name (from ~/.ssh/config)
  -r, --runtime STRING            Runtime: compose (default) or k3s
      --stack STRING              Stack path on server (default: /stacks/{service})
      --service STRING            Service name (default: app)
  -d, --domain STRING             Domain for Traefik routing
      --path STRING               Path prefix for routing (e.g., /api)
  -p, --port INT                  Container port
  -f, --force                     Overwrite existing config file

If no flags are provided, runs in interactive mode and prompts for each field.

Examples:
  # Interactive mode
  ssd init

  # Minimal non-interactive
  ssd init -s myserver

  # K3s runtime
  ssd init -s myserver -r k3s

  # Full non-interactive
  ssd init -s myserver --stack /stacks/myapp -d myapp.example.com -p 3000

  # Overwrite existing config
  ssd init -s myserver -f
`)
}
