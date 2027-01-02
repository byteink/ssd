//go:build integration && !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/byteink/ssd/compose"
	"github.com/byteink/ssd/config"
	"github.com/byteink/ssd/k8s"
	"github.com/stretchr/testify/require"
)

// Real CLI, shell hooks and Git archive. The fixture PATH contains only
// the tools below and a fake SSH that never executes the remote command.
func TestTargetedCLI(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "ssd")
	out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".").CombinedOutput()
	require.NoError(t, err, "%s", out)
	for _, rt := range []string{"k3s", "compose"} {
		t.Run(rt, func(t *testing.T) {
			testTargetedFailures(t, bin, rt)
			testTargetedSelection(t, bin, rt)
			t.Run("success", func(t *testing.T) {
				trace, out, err := runTargeted(t, bin, rt, "deploy", "web", "success")
				require.NoError(t, err, "%s\n%s", out, trace)
				assertSequence(t, trace, "PRE", "archive Dockerfile", "build -t ssd-sandbox-web:9",
					"image: ssd-sandbox-backend:17", "mv /stacks/sandbox/",
					"echo Wj0xCg== | base64 -d | install -m 600 /dev/stdin /stacks/sandbox/backend.env",
					"START_WEB", "POST")
				require.Contains(t, trace, "image: ssd-sandbox-web:9")
				if rt == "compose" {
					assertSequence(t, trace, "depends_on: !reset []", "config --services", "docker rollout -f compose.yaml -f ")
				}
			})
		})
	}
	t.Run("rollback", func(t *testing.T) {
		trace, out, err := runTargeted(t, bin, "k3s", "rollback", "web", "success")
		require.NoError(t, err, "%s", out)
		assertSequence(t, trace, "sed -i", "ssd-sandbox-web:7", "create configmap web-env",
			"apply -f /stacks/sandbox/manifests.yaml -l app=web", "rollout restart deployment/web")
		require.NotContains(t, trace, "rollout status")
		require.NotContains(t, trace, "POST")
	})
}

func testTargetedSelection(t *testing.T, bin, rt string) {
	t.Helper()
	for _, tc := range []struct{ target, fault, reached string }{
		{"worker", "transitive", "LIST"},
		{"web,worker", "stopped", "PROBE"},
		{",", "empty", ""},
	} {
		t.Run("selection-"+tc.fault, func(t *testing.T) {
			verb := "up"
			if tc.fault == "empty" {
				verb = "deploy"
			}
			trace, out, err := runTargeted(t, bin, rt, verb, tc.target, tc.fault)
			require.Error(t, err, "%s\n%s", out, trace)
			if tc.reached == "" {
				require.Empty(t, trace)
				return
			}
			require.Contains(t, trace, tc.reached)
			require.NotContains(t, trace, "mktemp")
			require.NotContains(t, trace, " pull ")
		})
	}
}

func testTargetedFailures(t *testing.T, bin, rt string) {
	t.Helper()
	for _, tc := range []struct{ fault, reached, forbidden string }{
		{"discovery", "LIST", "mktemp"},
		{"missing", "LIST", "mktemp"},
		{"stopped", "PROBE", "mktemp"},
		{"probe", "PROBE", "mktemp"},
		{"missing-stack", "PROBE", "mkdir -p"},
		{"first-read", "READ", "mktemp"},
		{"second-read", "REREAD", "mkdir -p"},
		{"pre", "PRE", "mktemp"},
		{"start", "START_WEB", "POST"},
		{"post", "POST", "sed -i"},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			trace, out, err := runTargeted(t, bin, rt, "update", "web", tc.fault)
			require.Error(t, err, "%s\n%s", out, trace)
			require.Contains(t, trace, tc.reached)
			require.NotContains(t, trace, tc.forbidden)
			if tc.fault != "start" && tc.fault != "post" {
				require.NotContains(t, trace, ".yaml.tmp")
				require.NotContains(t, trace, "START_WEB")
				require.NotContains(t, trace, "POST")
			}
			if tc.fault == "post" {
				require.Contains(t, out, "web is deployed and live")
				assertSequence(t, trace, "START_WEB", "POST")
			}
		})
	}
}

func assertSequence(t *testing.T, trace string, steps ...string) {
	t.Helper()
	rest := trace
	for _, step := range steps {
		_, after, ok := strings.Cut(rest, step)
		require.True(t, ok, "missing or out-of-order %q in\n%s", step, trace)
		rest = after
	}
}

const targetedConfig = `runtime: %s
server: synthetic.invalid
stack: /stacks/sandbox
cleanup: {retention: 0}
services:
  backend:
    env_file: backend.env
  worker:
    image: synthetic.invalid/worker:fixed
    depends_on: [web]
  web:
    depends_on: [backend]
    require_clean: true
    pre_deploy: ['echo PRE >>trace && test "$FAULT" != pre']
    post_deploy: ['echo POST >>trace && test "$FAULT" != post']
`

func runTargeted(t *testing.T, bin, rt, verb, target, fault string) (string, string, error) {
	t.Helper()
	dir := t.TempDir()
	for _, tool := range []string{"sh", "bash", "git", "tar", "cat"} {
		path, err := exec.LookPath(tool)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(path, filepath.Join(dir, tool)))
	}
	cfg := fmt.Sprintf(targetedConfig, rt)
	if fault == "unhealthy" {
		cfg = strings.Replace(cfg, "depends_on: [backend]", "depends_on: {backend: {condition: service_healthy}}", 1)
	}
	for name, body := range map[string]string{
		"ssh":         targetedSSH,
		"ssd.yaml":    cfg,
		"backend.env": "Z=1\n",
		"Dockerfile":  "FROM scratch\n",
		"manifest":    targetedManifest(t, rt),
		"trace":       "",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0700))
	}
	run := func(name string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), name, args...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=" + dir, "GIT_CONFIG_NOSYSTEM=1", "FAULT=" + fault}
		return cmd.CombinedOutput()
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "Dockerfile"},
		{"-c", "user.name=Test", "-c", "user.email=test@synthetic.invalid", "commit", "-qm", "fixture"},
	} {
		out, err := run("git", args...)
		require.NoError(t, err, "%s", out)
	}
	out, err := run(bin, verb, target, "--config", "ssd.yaml")
	trace, readErr := os.ReadFile(filepath.Join(dir, "trace"))
	require.NoError(t, readErr)
	for _, forbidden := range []string{
		"create configmap backend-env", "deployment/backend", "build -t ssd-sandbox-backend:",
		"docker rollout backend", "--force-recreate backend", "image: ssd-sandbox-backend:0",
	} {
		require.NotContains(t, string(trace), forbidden, "%s", out)
	}
	return string(trace), string(out), err
}

func targetedManifest(t *testing.T, rt string) string {
	t.Helper()
	generate := k8s.GenerateManifests
	if rt == "compose" {
		generate = compose.GenerateCompose
	}
	manifest, err := generate(map[string]*config.Config{
		"backend": {Name: "backend"},
		"web":     {Name: "web"},
		"worker":  {Name: "worker", Image: "synthetic.invalid/worker:fixed"},
	}, "/stacks/sandbox", map[string]int{"backend": 17, "web": 8})
	require.NoError(t, err)
	return manifest
}

const targetedSSH = `#!/bin/sh
set -eu
for cmd do :; done
printf '%s\n' "$cmd" >>trace
case "$cmd" in
  *"get deployments "*|*"compose ps "*".Service"*)
    echo LIST >>trace
    test "$FAULT" != discovery || exit 9
    if test "$FAULT" = transitive; then echo web; exit 0; fi
    test "$FAULT" = missing || echo backend
    if test "$FAULT" = unhealthy; then echo web; fi ;;
  *"get pods "*|*"compose ps "*"json"*)
    echo PROBE >>trace
    test "$FAULT" != probe || exit 9
    test "$FAULT" != stopped || exit 0
    case "$cmd" in
      *"json "*"backend"*) if test "$FAULT" = unhealthy; then echo '{"Service":"backend","State":"running","Health":"unhealthy"}'; exit 0; fi ;;
    esac
    case "$cmd" in
      *"get pods "*"app=web "*) echo pod/web-example ;;
      *"get pods "*) echo pod/backend-example ;;
      *"json web") echo '{"Service":"web","State":"running"}' ;;
      *) echo '{"Service":"backend","State":"running"}' ;;
    esac ;;
  *"test -d "*) if test "$FAULT" = missing-stack; then echo no; else echo yes; fi ;;
  "cat /stacks/sandbox/"*)
    if test -e read-once; then
      echo REREAD >>trace
      test "$FAULT" != second-read || exit 9
    else
      echo READ >>trace
      : >read-once
      test "$FAULT" != first-read || exit 9
    fi
    cat manifest ;;
  "mktemp -d") echo /tmp/fixture ;;
  "tar xf -"*)
    files=$(tar tf -)
    printf 'archive %s\n' "$files" >>trace ;;
  *"rollout status deployment/web "*|*"docker rollout web"|*"docker rollout -f compose.yaml -f "*" web"*)
    echo START_WEB >>trace
    test "$FAULT" != start ;;
esac
`

// After a failed rollback, a tag outside the retention window may still be live.
func TestPruneNeedsVerifiedVersion(t *testing.T) {
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace")
	const ssh = `#!/bin/sh
for cmd do :; done
printf '%s\n' "$cmd" >>"$TRACE"
case "$cmd" in
  *" images "*) printf 'ssd-sandbox-web:3\nssd-sandbox-web:2\nssd-sandbox-web:1\n' ;;
  "cat "*) exit 1 ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ssh"), []byte(ssh), 0700))
	t.Setenv("PATH", dir)
	t.Setenv("TRACE", trace)
	for _, rt := range []string{"compose", "k3s"} {
		root := &config.RootConfig{Runtime: rt, Server: "synthetic.invalid", Stack: "/stacks/sandbox",
			Services: map[string]*config.Config{"web": {}}}
		require.NoError(t, os.WriteFile(trace, nil, 0600))
		pruneImages(t.Context(), root, []string{"web"}, nil, false)
		got, err := os.ReadFile(trace)
		require.NoError(t, err)
		assertSequence(t, string(got), " images ", "cat /stacks/sandbox/")
		require.NotContains(t, string(got), " rmi ")
	}
}

func TestConditionalTargets(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "ssd")
	out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".").CombinedOutput()
	require.NoError(t, err, "%s", out)
	for _, targets := range []string{"web", "worker", "web,worker"} {
		trace, out, err := runTargeted(t, bin, "compose", "deploy", targets, "unhealthy")
		require.Error(t, err, "%s", out)
		require.Contains(t, out, "service_healthy")
		require.NotContains(t, trace, "mktemp")
		require.NotContains(t, trace, "START_WEB")
	}
}
