// Command homebrew prepares a GitHub Contents API update. Only the release
// workflow can submit it, after the stable release has been published.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"slices"
	"strings"
)

type release struct {
	Tag               string `json:"tag_name"`
	Draft, Prerelease *bool
	Assets            []struct{ Name, Digest string }
}

func (r release) stable(tag string) bool {
	return tag == r.Tag && r.Draft != nil && !*r.Draft && r.Prerelease != nil && !*r.Prerelease
}

func main() {
	if err := update(os.Getenv("GITHUB_REF_NAME"), os.Stdout); err != nil {
		log.Fatal(err)
	}
}

func readJSON(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func update(tag string, out io.Writer) error {
	var published release
	if err := readJSON("dist/release.json", &published); err != nil {
		return err
	}
	if !published.stable(tag) {
		return errors.New("expected a published stable release for the requested tag")
	}
	var current struct {
		SHA     string
		Content []byte
	}
	if err := readJSON("dist/current.json", &current); err != nil {
		return err
	}
	if !regexp.MustCompile(`^[a-f0-9]{40}$`).MatchString(current.SHA) {
		return errors.New("missing or invalid tap blob SHA")
	}
	order, err := compareVersion(tag, current.Content)
	if err != nil {
		return err
	}
	formula, err := published.formula()
	if err != nil {
		return err
	}
	if order == 0 {
		if !bytes.Equal(current.Content, formula) {
			return errors.New("existing formula differs for the same version")
		}
		return nil
	}
	return json.NewEncoder(out).Encode(map[string]any{
		"branch": "main", "sha": current.SHA, "content": formula,
		"message": "Brew formula update for ssd version " + tag,
	})
}

// Accept only canonical stable tags. A delayed run must never downgrade the tap.
func compareVersion(tag string, current []byte) (int, error) {
	if !bytes.Contains(current, []byte("class Ssd < Formula\n")) {
		return 0, errors.New("expected the existing SSD formula")
	}
	match := regexp.MustCompile(`(?m)^  version "([^"]+)"$`).FindSubmatch(current)
	if match == nil || !strings.HasPrefix(tag, "v") {
		return 0, errors.New("missing SSD version")
	}
	var versions [2][3]uint64
	for i, value := range []string{tag[1:], string(match[1])} {
		v := &versions[i]
		if _, err := fmt.Sscanf(value, "%d.%d.%d", &v[0], &v[1], &v[2]); err != nil {
			return 0, fmt.Errorf("invalid version: %w", err)
		}
		if fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) != value {
			return 0, errors.New("expected a stable major.minor.patch version")
		}
	}
	order := slices.Compare(versions[0][:], versions[1][:])
	if order < 0 {
		return 0, errors.New("refusing to downgrade SSD")
	}
	return order, nil
}

func (r release) formula() ([]byte, error) {
	var b bytes.Buffer
	fmt.Fprintf(&b, `# frozen_string_literal: true

class Ssd < Formula
  desc "Agentless remote deployment tool for Docker Compose stacks"
  homepage "https://github.com/byteink/ssd"
  version "%s"
  license "MIT"
`, r.Tag[1:])
	for _, system := range []struct{ block, platform string }{{"macos", "Darwin"}, {"linux", "Linux"}} {
		fmt.Fprintf(&b, "\n  on_%s do\n", system.block)
		for _, cpu := range []struct{ block, arch string }{{"intel", "x86_64"}, {"arm", "arm64"}} {
			name := "ssd_" + system.platform + "_" + cpu.arch + ".tar.gz"
			sum, err := r.checksum(name)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&b, `    on_%s do
      url "https://github.com/byteink/ssd/releases/download/%s/%s"
      sha256 "%s"
    end
`, cpu.block, r.Tag, name, sum)
		}
		b.WriteString("  end\n")
	}
	b.WriteString(`
  def install
    bin.install "ssd"
    (share/"ssd").install "skill"
  end

  test do
    system "#{bin}/ssd", "version"
  end
end
`)
	return b.Bytes(), nil
}

func (r release) checksum(name string) (string, error) {
	f, err := os.Open("dist/" + name)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	if err := errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	sum := fmt.Sprintf("%x", h.Sum(nil))
	for _, asset := range r.Assets {
		if asset.Name == name && asset.Digest == "sha256:"+sum {
			return sum, nil
		}
	}
	return "", fmt.Errorf("missing or mismatched release asset %s", name)
}
