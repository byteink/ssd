package deploy

import (
	"errors"
	"strings"
	"testing"

	"github.com/byteink/ssd/config"
	"github.com/byteink/ssd/ui"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func manifestFixture(t *testing.T, cfg *config.Config, opts *Options, versions map[string]int) string {
	t.Helper()
	content, err := generateManifest(opts.Runtime, opts.AllServices, cfg.StackPath(), versions)
	require.NoError(t, err)
	return content
}

func TestManifestRegenerationFailsClosed(t *testing.T) {
	for _, rt := range []string{"compose", "k3s"} {
		t.Run(rt, func(t *testing.T) {
			web := newK3sTestConfig()
			backend := *web
			backend.Name = "backend"
			opts := &Options{Runtime: rt, AllServices: map[string]*config.Config{"web": web, "backend": &backend}}
			valid := manifestFixture(t, web, opts, map[string]int{"web": 3, "backend": 12})
			withoutBackend := manifestFixture(t, web, &Options{Runtime: rt, AllServices: map[string]*config.Config{"web": web}}, map[string]int{"web": 3})
			image := "ssd-myapp-backend:12"
			require.Contains(t, valid, image)
			for _, tc := range []struct {
				name    string
				content string
				err     error
			}{
				{"read error with partial output", valid, errors.New("transport failed")},
				{"empty", " \n", nil},
				{"invalid YAML", valid + "\nbroken: [\n", nil},
				{"duplicate", valid + "---\n" + valid, nil},
				{"missing sibling", withoutBackend, nil},
				{"wrong image", strings.Replace(valid, image, "unrelated:12", 1), nil},
				{"tag suffix", strings.Replace(valid, image, image+"-rc", 1), nil},
				{"overflow", strings.Replace(valid, image, image+strings.Repeat("0", 30), 1), nil},
				{"stale target", strings.Replace(valid, "ssd-myapp-web:3", "ssd-myapp-web:4", 1), nil},
			} {
				t.Run(tc.name, func(t *testing.T) {
					client := new(MockDeployer)
					client.On("ReadManifest").Return(tc.content, tc.err).Once()
					client.On("CreateEnvFiles", mock.Anything).Return(nil).Maybe()
					client.On("CreateStack", mock.Anything).Return(nil).Maybe()
					r := ui.New(t.Output())
					defer r.Close()
					err := updateManifestStep(t.Context(), r, client, web, opts, rt, 4)
					client.AssertNumberOfCalls(t, "CreateEnvFiles", 0)
					client.AssertNumberOfCalls(t, "CreateStack", 0)
					require.Error(t, err)
					if tc.err != nil {
						require.ErrorIs(t, err, tc.err)
					}
				})
			}
		})
	}
}

func TestManifestRegenerationNewTargetPreservesPlaceholder(t *testing.T) {
	for _, rt := range []string{"compose", "k3s"} {
		t.Run(rt, func(t *testing.T) {
			web := newK3sTestConfig()
			opts := &Options{Runtime: rt, AllServices: map[string]*config.Config{
				"backend": {Name: "backend", Stack: web.Stack},
				"db":      {Name: "db", Stack: web.Stack, Image: "postgres:16"},
			}}
			existing := manifestFixture(t, web, opts, map[string]int{"backend": 0})
			opts.AllServices["web"] = web
			client := new(MockDeployer)
			client.On("ReadManifest").Return(existing, nil).Once()
			client.On("CreateEnvFiles", []string{"backend", "db", "web"}).Return(nil).Once()
			client.On("CreateStack", mock.MatchedBy(func(content string) bool {
				return strings.Contains(content, "ssd-myapp-backend:0") &&
					strings.Contains(content, "ssd-myapp-web:1") && strings.Contains(content, "postgres:16")
			})).Return(nil).Once()
			r := ui.New(t.Output())
			defer r.Close()
			require.NoError(t, updateManifestStep(t.Context(), r, client, web, opts, rt, 1))
			client.AssertExpectations(t)
		})
	}
}

func TestMissingManifestCannotResetUnselectedService(t *testing.T) {
	for _, rt := range []string{"k3s", "compose"} {
		for _, buildOnly := range []bool{false, true} {
			cfg := newK3sTestConfig()
			opts := &Options{Runtime: rt, BuildOnly: buildOnly, AllServices: map[string]*config.Config{
				"web": cfg, "backend": {Name: "backend", Stack: cfg.Stack},
			}}
			client := new(MockDeployer)
			client.On("StackExists").Return(false, nil)
			client.On("CreateEnvFiles", mock.Anything).Return(errors.New("unexpected write")).Maybe()
			err := DeployWithClient(cfg, client, opts)
			client.AssertNumberOfCalls(t, "CreateEnvFiles", 0)
			require.ErrorContains(t, err, "backend")
		}
	}
}

func TestManifestRegenerationAllowsOnlyPendingNewBuilds(t *testing.T) {
	for _, rt := range []string{"compose", "k3s"} {
		web := newK3sTestConfig()
		opts := &Options{Runtime: rt, BuildOnly: true, PendingBuilds: []string{"worker"}, AllServices: map[string]*config.Config{
			"web":     web,
			"backend": {Name: "backend", Stack: web.Stack},
		}}
		existing := manifestFixture(t, web, opts, map[string]int{"web": 3, "backend": 12})
		opts.AllServices["worker"] = &config.Config{Name: "worker", Stack: web.Stack}
		client := new(MockDeployer)
		client.On("ReadManifest").Return(existing, nil).Once()
		client.On("CreateEnvFiles", []string{"backend", "web", "worker"}).Return(nil).Once()
		client.On("CreateStack", mock.MatchedBy(func(content string) bool {
			return strings.Contains(content, "ssd-myapp-web:4") && strings.Contains(content, "ssd-myapp-backend:12") && strings.Contains(content, "ssd-myapp-worker:0")
		})).Return(nil).Once()
		r := ui.New(t.Output())
		err := updateManifestStep(t.Context(), r, client, web, opts, rt, 4)
		r.Close()
		require.NoError(t, err)
		client.AssertExpectations(t)
	}
}
