package main

import (
	"errors"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/byteink/ssd/config"
	"github.com/byteink/ssd/internal/testhelpers"
	"github.com/byteink/ssd/remote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

// TestProvisionParsing tests the flag parsing for provision command
func TestProvisionParsing(t *testing.T) {
	tests := []struct {
		name           string
		args           []string
		expectedServer string
		expectedEmail  string
		shouldPrompt   bool
		configExists   bool
		configServer   string
	}{
		{
			name:           "both flags provided",
			args:           []string{"--server", "myserver", "--email", "admin@example.com"},
			expectedServer: "myserver",
			expectedEmail:  "admin@example.com",
			shouldPrompt:   false,
			configExists:   false,
		},
		{
			name:           "only email, server from config",
			args:           []string{"--email", "admin@example.com"},
			expectedServer: "testserver",
			expectedEmail:  "admin@example.com",
			shouldPrompt:   false,
			configExists:   true,
			configServer:   "testserver",
		},
		{
			name:           "only server, should prompt for email",
			args:           []string{"--server", "myserver"},
			expectedServer: "myserver",
			shouldPrompt:   true,
			configExists:   false,
		},
		{
			name:           "no flags, server from config, should prompt for email",
			args:           []string{},
			expectedServer: "testserver",
			shouldPrompt:   true,
			configExists:   true,
			configServer:   "testserver",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var parsedServer, parsedEmail string

			// Parse flags manually to simulate runProvision behavior
			i := 0
			for i < len(tt.args) {
				switch tt.args[i] {
				case "--server":
					if i+1 < len(tt.args) {
						parsedServer = tt.args[i+1]
						i += 2
					} else {
						t.Fatal("--server requires a value")
					}
				case "--email":
					if i+1 < len(tt.args) {
						parsedEmail = tt.args[i+1]
						i += 2
					} else {
						t.Fatal("--email requires a value")
					}
				default:
					i++
				}
			}

			// If no server flag and config exists, use config server
			if parsedServer == "" && tt.configExists {
				parsedServer = tt.configServer
			}

			// Verify parsed server
			if tt.expectedServer != "" && parsedServer != tt.expectedServer {
				t.Errorf("Expected server=%q, got %q", tt.expectedServer, parsedServer)
			}

			// Verify parsed email
			if !tt.shouldPrompt && parsedEmail != tt.expectedEmail {
				t.Errorf("Expected email=%q, got %q", tt.expectedEmail, parsedEmail)
			}

			// Verify prompt requirement
			if tt.shouldPrompt && parsedEmail != "" {
				t.Error("Expected email to be empty (requiring prompt), but got value")
			}
		})
	}
}

// TestDeployAllServices tests that deploy with no args resolves all services in sorted order
func TestDeployAllServices(t *testing.T) {
	rootCfg := &config.RootConfig{
		Server: "testserver",
		Services: map[string]*config.Config{
			"web": {},
			"api": {},
			"db":  {Image: "postgres:16"},
		},
	}

	services := rootCfg.ListServices()
	sort.Strings(services)

	if len(services) != 3 {
		t.Fatalf("Expected 3 services, got %d", len(services))
	}

	// Verify sorted order: api, db, web
	expected := []string{"api", "db", "web"}
	for i, name := range services {
		if name != expected[i] {
			t.Errorf("Expected service[%d]=%q, got %q", i, expected[i], name)
		}
	}

	// Verify each service can be resolved
	for _, name := range services {
		cfg, err := rootCfg.GetService(name)
		if err != nil {
			t.Errorf("Failed to get service %q: %v", name, err)
			continue
		}
		if cfg.Server != "testserver" {
			t.Errorf("Service %q: expected server=testserver, got %q", name, cfg.Server)
		}
	}
}

// TestDeployServiceReturnsError tests that deployService returns errors instead of exiting
func TestDeployServiceReturnsError(t *testing.T) {
	rootCfg := &config.RootConfig{
		Server: "testserver",
		Services: map[string]*config.Config{
			"web": {},
		},
	}

	err := deployService(rootCfg, "nonexistent")
	if err == nil {
		t.Fatal("Expected error for nonexistent service, got nil")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("Expected 'not found' in error, got: %v", err)
	}
}

func TestScaleCommand_K3s(t *testing.T) {
	cfg := &config.Config{Name: "web", Stack: "/stacks/myapp"}
	got := scaleCommand("k3s", cfg, 3)
	want := "k3s kubectl scale deployment/web -n myapp --replicas=3"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestScaleCommand_Compose(t *testing.T) {
	cfg := &config.Config{Name: "web", Stack: "/stacks/myapp"}
	got := scaleCommand("compose", cfg, 4)
	want := "cd /stacks/myapp && docker compose up -d --scale web=4 --no-recreate"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestScaleCommand_ZeroReplicas(t *testing.T) {
	cfg := &config.Config{Name: "worker", Stack: "/stacks/myapp"}
	got := scaleCommand("k3s", cfg, 0)
	if !strings.Contains(got, "--replicas=0") {
		t.Errorf("expected --replicas=0 in %q", got)
	}
}

// TestMainDispatch_ScaleRegistered verifies the "scale" command routes through
// printScaleHelp when -h is passed (end-to-end routing smoke test).
func TestMainDispatch_ScaleRegistered(t *testing.T) {
	// Redirect stdout to capture printScaleHelp output.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = oldStdout }()

	oldArgs := os.Args
	os.Args = []string{"ssd", "scale", "-h"}
	defer func() { os.Args = oldArgs }()

	done := make(chan struct{})
	go func() {
		main()
		close(done)
	}()
	<-done
	_ = w.Close()

	buf := make([]byte, 4096)
	n, _ := r.Read(buf)
	out := string(buf[:n])
	if !strings.Contains(out, "ssd scale - Live-scale a service") {
		t.Errorf("expected scale help output, got: %s", out)
	}
}

// TestMainDispatch_UpdateAliasRegistered verifies the "update" alias routes
// through runDeploy (its -h prints the deploy help).
func TestMainDispatch_UpdateAliasRegistered(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = oldStdout }()

	oldArgs := os.Args
	os.Args = []string{"ssd", "update", "-h"}
	defer func() { os.Args = oldArgs }()

	done := make(chan struct{})
	go func() {
		main()
		close(done)
	}()
	<-done
	_ = w.Close()

	buf := make([]byte, 4096)
	n, _ := r.Read(buf)
	if out := string(buf[:n]); !strings.Contains(out, "ssd deploy - Build and deploy services") {
		t.Errorf("expected deploy help from `update -h`, got: %s", out)
	}
}

// --- ssd prune flag parsing ---

func TestParsePruneFlags_Defaults(t *testing.T) {
	got, err := parsePruneFlags(nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// No flags = orphan-service-only mode (current behavior).
	want := pruneFlags{orphans: true}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParsePruneFlags_Images(t *testing.T) {
	got, err := parsePruneFlags([]string{"--images"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := pruneFlags{images: true}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParsePruneFlags_AllExpandsEverything(t *testing.T) {
	got, err := parsePruneFlags([]string{"--all"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := pruneFlags{orphans: true, images: true, buildCache: true, dangling: true}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParsePruneFlags_MultipleCombined(t *testing.T) {
	got, err := parsePruneFlags([]string{"--images", "--build-cache", "--dry-run"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := pruneFlags{images: true, buildCache: true, dryRun: true}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParsePruneFlags_KeepOverride(t *testing.T) {
	got, err := parsePruneFlags([]string{"--images", "--keep", "5"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.keep == nil || *got.keep != 5 {
		t.Errorf("expected keep=5, got %+v", got.keep)
	}
}

func TestParsePruneFlags_KeepRequiresValue(t *testing.T) {
	if _, err := parsePruneFlags([]string{"--images", "--keep"}); err == nil {
		t.Fatal("expected error when --keep has no value")
	}
}

func TestParsePruneFlags_KeepRejectsNegative(t *testing.T) {
	if _, err := parsePruneFlags([]string{"--keep", "-1"}); err == nil {
		t.Fatal("expected error when --keep is negative")
	}
}

func TestParsePruneFlags_UnknownFlag(t *testing.T) {
	if _, err := parsePruneFlags([]string{"--bogus"}); err == nil {
		t.Fatal("expected error for unknown flag")
	}
}

// TestExtractGlobalFlags exercises the global --config / --env / -e
// stripper that runs before any per-command parser. The package-level
// state it writes into is reset between subtests so cases stay
// independent.
func TestExtractGlobalFlags(t *testing.T) {
	tests := []struct {
		name       string
		in         []string
		wantConfig string
		wantEnv    string
		wantOut    []string
		wantErr    bool
	}{
		{
			name:    "no flags",
			in:      []string{"deploy", "web"},
			wantOut: []string{"deploy", "web"},
		},
		{
			name:       "--config space form",
			in:         []string{"--config", "alt/ssd.yaml", "deploy"},
			wantConfig: "alt/ssd.yaml",
			wantOut:    []string{"deploy"},
		},
		{
			name:       "--config equals form",
			in:         []string{"--config=alt/ssd.yaml", "deploy"},
			wantConfig: "alt/ssd.yaml",
			wantOut:    []string{"deploy"},
		},
		{
			name:    "--env space form",
			in:      []string{"--env", "prod"},
			wantEnv: "prod",
			wantOut: []string{},
		},
		{
			name:    "-e space form",
			in:      []string{"-e", "dev", "deploy"},
			wantEnv: "dev",
			wantOut: []string{"deploy"},
		},
		{
			name:    "--env equals form",
			in:      []string{"--env=qa"},
			wantEnv: "qa",
			wantOut: []string{},
		},
		{
			name:       "both flags interleaved with args",
			in:         []string{"deploy", "--env", "prod", "web", "--config=alt.yaml"},
			wantConfig: "alt.yaml",
			wantEnv:    "prod",
			wantOut:    []string{"deploy", "web"},
		},
		{
			name:    "double-dash stops parsing",
			in:      []string{"logs", "--", "--env", "prod"},
			wantOut: []string{"logs", "--", "--env", "prod"},
		},
		{
			name:    "missing --config value",
			in:      []string{"--config"},
			wantErr: true,
		},
		{
			name:    "missing --env value",
			in:      []string{"--env"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			globalConfigPath = ""
			globalEnvName = ""
			out, err := extractGlobalFlags(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if globalConfigPath != tt.wantConfig {
				t.Errorf("globalConfigPath = %q, want %q", globalConfigPath, tt.wantConfig)
			}
			if globalEnvName != tt.wantEnv {
				t.Errorf("globalEnvName = %q, want %q", globalEnvName, tt.wantEnv)
			}
			if !equalSlices(out, tt.wantOut) {
				t.Errorf("out = %v, want %v", out, tt.wantOut)
			}
		})
	}
}

func equalSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestParseServiceList(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"empty", nil, nil},
		{"single", []string{"web"}, []string{"web"}},
		{"comma", []string{"web,api"}, []string{"web", "api"}},
		{"comma spaces", []string{"web, api , db"}, []string{"web", "api", "db"}},
		{"multiple args", []string{"web", "api"}, []string{"web", "api"}},
		{"mixed", []string{"web,api", "db"}, []string{"web", "api", "db"}},
		{"dedup", []string{"web,web", "api"}, []string{"web", "api"}},
		{"empty parts", []string{"web,,api,"}, []string{"web", "api"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseServiceList(tc.args)
			if !equalSlices(got, tc.want) {
				t.Errorf("parseServiceList(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestTargetedDeployNeverExpandsSelection(t *testing.T) {
	closure := []string{"web", "api", "db"}
	named := []string{"web", "api"}
	deps := sortedExcept(closure, named)
	assert.Equal(t, []string{"db"}, deps)
	assert.Equal(t, []string{"web", "api"}, named)
	root := &config.RootConfig{Services: map[string]*config.Config{"db": {}}}
	cfg := &config.Config{Stack: "/stacks/test"}
	for _, tc := range []struct {
		out  string
		err  error
		want string
	}{
		{"web\napi\n", nil, "dependency db is missing"},
		{"db\n", errors.New("unavailable"), "cannot verify"},
		{"db\n", nil, ""},
	} {
		executor := new(testhelpers.MockExecutor)
		client := remote.NewClientWithExecutor(cfg, executor)
		executor.On("Run", "ssh", mock.Anything).Return(tc.out, tc.err).Once()
		err := requireDeployed(root, cfg, client, deps)
		if tc.want == "" {
			assert.NoError(t, err)
		} else {
			assert.ErrorContains(t, err, tc.want)
		}
		executor.AssertExpectations(t)
	}
}

// TestLoadAllServices_ReturnsFullConfig is the v0.20.0 subset-deploy
// regression: the manifest is regenerated from this map, so a targeted
// deploy of a subset must still resolve every service (else a depends_on to
// a non-deployed service produces an invalid compose.yaml).
func TestLoadAllServices_ReturnsFullConfig(t *testing.T) {
	rootCfg := &config.RootConfig{
		Server: "s",
		Services: map[string]*config.Config{
			"backend":     {DependsOn: config.Dependencies{{Name: "bytebucket"}}},
			"web":         {DependsOn: config.Dependencies{{Name: "meilisearch"}}},
			"bytebucket":  {Image: "bytebucket:1"},
			"meilisearch": {Image: "meili:1"},
		},
	}
	all, err := loadAllServices(rootCfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{"backend", "web", "bytebucket", "meilisearch"} {
		if _, ok := all[want]; !ok {
			t.Errorf("loadAllServices missing %q; got %v keys", want, len(all))
		}
	}
}

// `ssd config` must show which build args a service declares without ever
// resolving them: the reference is printed verbatim, never the stored value.
func TestPrintConfig_BuildArgsPrintedUnresolved(t *testing.T) {
	cfg := &config.Config{
		Name:       "api",
		Server:     "myserver",
		Stack:      "/stacks/myapp",
		Dockerfile: "./Dockerfile",
		Context:    ".",
		Port:       80,
		BuildArgs: map[string]string{
			"MAXMIND_LICENSE_KEY": "${secret:MAXMIND_LICENSE_KEY}",
			"BUILD_CHANNEL":       "stable",
		},
	}

	var out strings.Builder
	printConfig(&out, cfg, "  ")

	got := out.String()
	for _, want := range []string{
		"build_args:",
		"BUILD_CHANNEL: stable",
		"MAXMIND_LICENSE_KEY: ${secret:MAXMIND_LICENSE_KEY}",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q in config output, got:\n%s", want, got)
		}
	}
	// Sorted, so repeated runs are diffable.
	if strings.Index(got, "BUILD_CHANNEL") > strings.Index(got, "MAXMIND_LICENSE_KEY") {
		t.Errorf("build_args should be printed in sorted key order, got:\n%s", got)
	}
}

func TestPrintConfig_NoBuildArgsSectionWhenUnset(t *testing.T) {
	cfg := &config.Config{Name: "api", Server: "myserver", Stack: "/stacks/myapp", Port: 80}

	var out strings.Builder
	printConfig(&out, cfg, "  ")

	if strings.Contains(out.String(), "build_args") {
		t.Errorf("expected no build_args section, got:\n%s", out.String())
	}
}

func TestPrintConfig_BuildSecretsPrintedUnresolved(t *testing.T) {
	cfg := &config.Config{
		Name: "api", Server: "myserver", Stack: "/stacks/myapp", Port: 80,
		BuildSecrets: map[string]string{"MAXMIND_LICENSE_KEY": "${secret:MAXMIND_LICENSE_KEY}"},
	}

	var out strings.Builder
	printConfig(&out, cfg, "  ")

	got := out.String()
	if !strings.Contains(got, "build_secrets:") {
		t.Errorf("expected build_secrets section, got:\n%s", got)
	}
	if !strings.Contains(got, "MAXMIND_LICENSE_KEY: ${secret:MAXMIND_LICENSE_KEY}") {
		t.Errorf("expected unresolved reference, got:\n%s", got)
	}
}

// `ssd secret list` is an inventory, not a dump: values never reach stdout.
func TestSecretKeys_NamesOnlyNeverValues(t *testing.T) {
	content := "API_KEY=sk-live-abcdef\nDATABASE_URL=postgres://u:p@h/db\n\nMALFORMED\n"

	keys := secretKeys(content)

	assert.Equal(t, []string{"API_KEY", "DATABASE_URL"}, keys)
	for _, k := range keys {
		assert.NotContains(t, k, "=")
	}
	assert.NotContains(t, strings.Join(keys, "\n"), "sk-live-abcdef")
}

func TestSecretKeys_Empty(t *testing.T) {
	assert.Empty(t, secretKeys(""))
	assert.Empty(t, secretKeys("\n  \n"))
}

// The three pre-deploy states need different actions from the operator, so
// they need different messages.
func TestNoSecretsMessage_DistinguishesStates(t *testing.T) {
	undeployed := noSecretsMessage("backend", "expensia", false)
	assert.Contains(t, undeployed, "backend")
	assert.Contains(t, undeployed, "expensia")
	assert.Contains(t, undeployed, "not deployed")

	deployed := noSecretsMessage("backend", "expensia", true)
	assert.Contains(t, deployed, "backend")
	assert.NotContains(t, deployed, "not deployed")
}

// A service whose config fails validation (here: env_file pointing at a file
// that does not exist locally) must not crash `ssd config`. GetService returns
// nil + error; the all-services loop used to drop the error and hand the nil
// to printConfig.
func TestPrintAllConfigs_InvalidServiceReportedNotPanicked(t *testing.T) {
	root := &config.RootConfig{
		Runtime: "k3s",
		Server:  "myserver",
		Stack:   "/stacks/myapp",
		Services: map[string]*config.Config{
			"prebuilt": {Image: "redis:7-alpine", Port: 6379},
			"built":    {Context: ".", Dockerfile: "./Dockerfile", Port: 3000, EnvFile: "./does-not-exist.env"},
		},
	}

	var out strings.Builder
	err := printAllConfigs(&out, root)
	if err == nil {
		t.Fatal("expected an error for the invalid service, got nil")
	}

	got := out.String()
	for _, want := range []string{"prebuilt:", "image: redis:7-alpine", "built:", "env_file not found"} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q in output, got:\n%s", want, got)
		}
	}
}

func TestDeployCannotRedirectToSibling(t *testing.T) {
	root := &config.RootConfig{Server: "srv", Stack: "/stacks/test", Services: map[string]*config.Config{
		"web": {Name: "backend"}, "backend": {},
	}}
	_, err := loadAllServices(root)
	assert.ErrorContains(t, err, "backend")
}
