package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/byteink/ssd/config"
	"gopkg.in/yaml.v3"
)

// ImageVersion accepts only the canonical numeric tags produced by SSD.
// An explicit :0 is a first-deploy placeholder, distinct from a missing tag.
func ImageVersion(image, imageName string) (int, error) {
	tag, ok := strings.CutPrefix(image, imageName+":")
	v, err := strconv.Atoi(tag)
	if !ok || err != nil || v < 0 || v == math.MaxInt || strconv.Itoa(v) != tag {
		return 0, fmt.Errorf("invalid image version for %s", imageName)
	}
	return v, nil
}

// ManifestImages reads only the service image fields. A matching string in a
// command, comment or different service cannot stand in for a missing tag.
func ManifestImages(content, rt string) (map[string]string, error) {
	d := yaml.NewDecoder(strings.NewReader(content))
	if rt == "k3s" {
		return deploymentImages(d, strings.Count(content, "\n")+1)
	}
	var doc struct {
		Services map[string]struct{ Image string }
	}
	if err := d.Decode(&doc); err != nil || len(doc.Services) == 0 {
		return nil, errors.New("invalid or empty Compose manifest")
	}
	if err := d.Decode(new(yaml.Node)); err != io.EOF {
		return nil, errors.New("unexpected data after Compose manifest")
	}
	images := make(map[string]string, len(doc.Services))
	for name, service := range doc.Services {
		if name == "" || service.Image == "" {
			return nil, errors.New("missing Compose service name or image")
		}
		images[name] = service.Image
	}
	return images, nil
}

type deploymentDoc struct {
	Kind     string
	Metadata struct{ Name string }
	Spec     struct {
		Template struct {
			Spec struct {
				Containers []struct{ Name, Image string }
			}
		}
	}
}

func (doc deploymentDoc) recordImage(images map[string]string) error {
	if doc.Kind != "Deployment" {
		return nil
	}
	name := doc.Metadata.Name
	containers := doc.Spec.Template.Spec.Containers
	if len(containers) != 1 || containers[0].Name != name || containers[0].Image == "" || images[name] != "" {
		return errors.New("missing or ambiguous Deployment image")
	}
	images[name] = containers[0].Image
	return nil
}

// Every document separator starts a new line, bounding the number of resources.
func deploymentImages(d *yaml.Decoder, lines int) (map[string]string, error) {
	images := make(map[string]string)
	for range lines + 1 {
		var doc deploymentDoc
		err := d.Decode(&doc)
		if err == io.EOF && len(images) > 0 {
			return images, nil
		}
		if err != nil || doc.Kind == "" || doc.Metadata.Name == "" {
			return nil, errors.New("invalid or empty Kubernetes manifest")
		}
		if err := doc.recordImage(images); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("too many Kubernetes resources")
}

// ManifestExists distinguishes a fresh stack from an inconclusive probe.
func (c *Client) ManifestExists(ctx context.Context, filename string) (bool, error) {
	dir := c.cfg.StackPath()
	path := filepath.Join(dir, filename)
	cmd := fmt.Sprintf("if test -d %[1]s && ! test -x %[1]s; then exit 1; fi; "+
		"if test -f %[2]s; then echo yes; elif test -e %[2]s || test -L %[2]s; then exit 1; else echo no; fi",
		shellescape.Quote(dir), shellescape.Quote(path))
	out, err := c.SSH(ctx, cmd)
	if err != nil {
		return false, err
	}
	switch strings.TrimSpace(out) {
	case "yes":
		return true, nil
	case "no":
		return false, nil
	default:
		return false, fmt.Errorf("unexpected response checking %s", filename)
	}
}

// ReadStackManifest is called only after first-deploy initialization.
func (c *Client) ReadStackManifest(ctx context.Context, filename string) (string, error) {
	path := filepath.Join(c.cfg.StackPath(), filename)
	content, err := c.SSH(ctx, "cat "+shellescape.Quote(path))
	if err != nil {
		return "", fmt.Errorf("failed to read %s: %w", filename, err)
	}
	if strings.TrimSpace(content) == "" {
		return "", fmt.Errorf("empty %s", filename)
	}
	return content, nil
}

// ManifestVersion allows a new target only in a readable, valid manifest.
func ManifestVersion(content, rt string, cfg *config.Config) (int, error) {
	images, err := ManifestImages(content, rt)
	if err != nil {
		return 0, err
	}
	image, found := images[cfg.Name]
	if !found || cfg.IsPrebuilt() {
		return 0, nil
	}
	return ImageVersion(image, cfg.ImageName())
}
