package remote

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestManifestImages(t *testing.T) {
	const dep = `kind: Deployment
metadata: {name: api}
spec:
  template:
    spec:
      containers:
        - name: api
          image: "ssd-app-api:4"
`
	const compose = "services:\n  api:\n    image: 'ssd-app-api:4'\n    command: 'image: ssd-app-api:78'\n"
	for rt, content := range map[string]string{
		"compose": compose,
		"k3s":     "kind: Namespace\nmetadata: {name: app}\n---\n" + dep,
	} {
		images, err := ManifestImages(content, rt)
		require.NoError(t, err)
		require.Equal(t, map[string]string{"api": "ssd-app-api:4"}, images)
	}
	for _, tc := range []struct{ rt, content string }{
		{"compose", "services: {}"},
		{"compose", compose + "    image: foo\n"},
		{"compose", compose + "---\n" + compose},
		{"compose", "services: {api: {}}"},
		{"k3s", "kind: Service\nmetadata: {name: api}\n"},
		{"k3s", dep + "---\n" + dep},
		{"k3s", dep + "        - name: api\n          image: ssd-app-api:7\n"},
		{"k3s", strings.Replace(dep, "- name: api", "- name: other", 1)},
		{"k3s", dep + "---\ninvalid: [\n"},
		{"k3s", ""},
	} {
		images, err := ManifestImages(tc.content, tc.rt)
		require.Error(t, err, tc.content)
		require.Nil(t, images)
	}
}

func TestImageVersion(t *testing.T) {
	for _, image := range []string{"", "other:1", "ssd-app-api", "ssd-app-api:01",
		"ssd-app-api:-1", "ssd-app-api:+1", "ssd-app-api:1-rc", "ssd-app-api:1@sha256:abc",
		"ssd-app-api:9223372036854775808"} {
		_, err := ImageVersion(image, "ssd-app-api")
		require.Error(t, err, image)
	}
	for image, want := range map[string]int{"ssd-app-api:0": 0, "ssd-app-api:132": 132} {
		v, err := ImageVersion(image, "ssd-app-api")
		require.NoError(t, err)
		require.Equal(t, want, v)
	}
}
