package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	tag       = "v0.28.0"
	blob      = "0123456789abcdef0123456789abcdef01234567"
	installed = "class Ssd < Formula\n  version \"0.27.3\"\nend\n"
)

func fixture(t *testing.T, releaseTag string) {
	t.Helper()
	t.Chdir(t.TempDir())
	require.NoError(t, os.Mkdir("dist", 0700))
	writeJSON(t, "dist/current.json", map[string]any{
		"sha": blob, "content": []byte(installed),
	})
	var assets []map[string]string
	for _, platform := range []string{"Darwin_arm64", "Darwin_x86_64", "Linux_arm64", "Linux_x86_64"} {
		name := "ssd_" + platform + ".tar.gz"
		require.NoError(t, os.WriteFile("dist/"+name, []byte(name), 0600))
		assets = append(assets, map[string]string{"name": name, "digest": fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(name)))})
	}
	writeJSON(t, "dist/release.json", map[string]any{"tag_name": releaseTag, "assets": assets, "draft": false, "prerelease": false})
}

func writeJSON(t *testing.T, name string, data any) {
	t.Helper()
	b, err := json.Marshal(data)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(name, b, 0600))
}

func TestTapUpdate(t *testing.T) {
	fixture(t, tag)
	var out bytes.Buffer
	require.NoError(t, update(tag, &out))
	var request struct {
		Branch, SHA, Message string
		Content              []byte
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &request))
	require.Equal(t, "main", request.Branch)
	require.Equal(t, blob, request.SHA)
	require.Contains(t, request.Message, tag)
	formula := string(request.Content)
	require.Contains(t, formula, "class Ssd < Formula")
	require.Contains(t, formula, `version "0.28.0"`)
	require.Contains(t, formula, `bin.install "ssd"`)
	require.Contains(t, formula, `(share/"ssd").install "skill"`)
	require.Contains(t, formula, `system "#{bin}/ssd", "version"`)
	require.Equal(t, 4, strings.Count(formula, "sha256 "))
	for _, platform := range []string{"Darwin_arm64", "Darwin_x86_64", "Linux_arm64", "Linux_x86_64"} {
		name := "ssd_" + platform + ".tar.gz"
		require.Regexp(t, fmt.Sprintf(`url "https://github.com/byteink/ssd/releases/download/v0.28.0/%s"\s+sha256 "%x"`, name, sha256.Sum256([]byte(name))), formula)
	}
	writeJSON(t, "dist/current.json", map[string]any{"content": request.Content, "sha": blob})
	out.Reset()
	require.NoError(t, update(tag, &out))
	require.Empty(t, out.Bytes(), "identical retry must not write the tap")
}

func TestRejectUnsafeUpdates(t *testing.T) {
	for _, tc := range []struct{ name, tag, file, from, to string }{
		{"older candidate", tag, "current.json", "0.27.3", "0.100.0"},
		{"conflicting retry", tag, "current.json", "0.27.3", "0.28.0"},
		{"missing version", tag, "current.json", "version", "unknown"},
		{"missing SHA", tag, "current.json", blob, ""},
		{"wrong formula", tag, "current.json", "class Ssd", "class Other"},
		{"cannot inject tag", "v0.28.0\";", "", "", ""},
		{"prerelease", "v0.28.0-rc1", "", "", ""},
		{"wrong release", tag, "release.json", tag, "v0.27.3"},
		{"draft", tag, "release.json", `"draft":false`, `"draft":true`},
		{"unknown draft status", tag, "release.json", "draft", "other"},
		{"unstable", tag, "release.json", `"prerelease":false`, `"prerelease":true`},
		{"missing asset", tag, "release.json", "Darwin_arm64", "Windows_arm64"},
		{"bad digest", tag, "release.json", "sha256:", "sha256:0"},
		{"local tamper", tag, "ssd_Linux_arm64.tar.gz", "ssd", "changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture(t, tc.tag)
			if tc.file != "" {
				mutate(t, tc.file, tc.from, tc.to)
			}
			var out bytes.Buffer
			require.Error(t, update(tc.tag, &out))
			require.Empty(t, out.Bytes())
		})
	}
}

func mutate(t *testing.T, file, from, to string) {
	t.Helper()
	path := "dist/" + file
	if file == "current.json" && from != blob {
		writeJSON(t, path, map[string]any{"content": []byte(strings.Replace(installed, from, to, 1)), "sha": blob})
		return
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(data), from)
	require.NoError(t, os.WriteFile(path, bytes.Replace(data, []byte(from), []byte(to), 1), 0600))
}
