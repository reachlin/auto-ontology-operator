/*
Copyright 2026 reachlin.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package helm wraps the Helm SDK for the AutoOntology controller: it loads
// the vendored chart from the embedded filesystem and drives
// install/upgrade/status/uninstall against the cluster the manager runs on.
package helm

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
	"sync"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/release"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
)

//go:embed all:auto-ontology
var chartFS embed.FS

// ChartName is the vendored chart directory inside the embed.FS.
const ChartName = "auto-ontology"

// Client drives one helm release per AutoOntology CR.
//
// The release-storage driver (Secrets) bakes its namespace in at
// action.Configuration.Init time and cannot be switched afterwards, so the
// client holds one action.Configuration per namespace, created lazily. This
// is the multi-tenant shape: releases in different namespaces never share a
// config.
type Client struct {
	restConfig *rest.Config

	mu      sync.Mutex
	configs map[string]*action.Configuration
}

// New builds a helm client for the given REST config.
func New(restConfig *rest.Config) (*Client, error) {
	return &Client{
		restConfig: restConfig,
		configs:    map[string]*action.Configuration{},
	}, nil
}

// config returns the action configuration for one namespace, creating it on
// first use.
func (c *Client) config(namespace string) (*action.Configuration, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.configs[namespace]; ok {
		return existing, nil
	}
	config := new(action.Configuration)
	getter := &restClientGetter{config: c.restConfig}
	// The namespace argument is what pins the release-storage driver; the
	// SDK's debug logging is deliberately quiet here.
	if err := config.Init(getter, namespace, "secret", func(format string, v ...interface{}) {}); err != nil {
		return nil, fmt.Errorf("init helm action config for namespace %s: %w", namespace, err)
	}
	c.configs[namespace] = config
	return config, nil
}

// LoadChart loads the embedded chart, ready for install/upgrade.
func (c *Client) LoadChart() (*chart.Chart, error) {
	files := []*loader.BufferedFile{}
	err := fs.WalkDir(chartFS, ChartName, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := chartFS.ReadFile(p)
		if err != nil {
			return err
		}
		// BufferedFile names are chart-root-relative and bare ("Chart.yaml",
		// "templates/backend.yaml") — the loader matches them exactly.
		files = append(files, &loader.BufferedFile{
			Name: strings.TrimPrefix(p, ChartName+"/"),
			Data: data,
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk embedded chart: %w", err)
	}
	loaded, err := loader.LoadFiles(files)
	if err != nil {
		return nil, fmt.Errorf("load embedded chart: %w", err)
	}
	return loaded, nil
}

// Install creates the release.
func (c *Client) Install(namespace, releaseName string, chrt *chart.Chart, values map[string]any) (*release.Release, error) {
	cfg, err := c.config(namespace)
	if err != nil {
		return nil, err
	}
	install := action.NewInstall(cfg)
	install.Namespace = namespace
	install.ReleaseName = releaseName
	install.CreateNamespace = true
	install.Wait = false // rollouts are tracked by the controller, not helm
	return install.Run(chrt, values)
}

// Upgrade updates the release. Returns a nil release when the values/chart
// did not change.
func (c *Client) Upgrade(namespace, releaseName string, chrt *chart.Chart, values map[string]any) (*release.Release, error) {
	cfg, err := c.config(namespace)
	if err != nil {
		return nil, err
	}
	upgrade := action.NewUpgrade(cfg)
	upgrade.Namespace = namespace
	upgrade.Wait = false
	return upgrade.Run(releaseName, chrt, values)
}

// Status reports the release state (deployed/pending-install/...).
func (c *Client) Status(namespace, releaseName string) (release.Status, error) {
	cfg, err := c.config(namespace)
	if err != nil {
		return release.StatusUnknown, err
	}
	status := action.NewStatus(cfg)
	rel, err := status.Run(releaseName)
	if err != nil {
		return release.StatusUnknown, err
	}
	return rel.Info.Status, nil
}

// Uninstall removes the release.
func (c *Client) Uninstall(namespace, releaseName string) error {
	cfg, err := c.config(namespace)
	if err != nil {
		return err
	}
	_, err = action.NewUninstall(cfg).Run(releaseName)
	return err
}

// restClientGetter implements the genericclioptions.RESTClientGetter
// interface the helm SDK needs, backed by a fixed *rest.Config.
type restClientGetter struct {
	config *rest.Config
}

func (g *restClientGetter) ToRESTConfig() (*rest.Config, error) {
	return g.config, nil
}

func (g *restClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	client, err := discovery.NewDiscoveryClientForConfig(g.config)
	if err != nil {
		return nil, err
	}
	return memory.NewMemCacheClient(client), nil
}

func (g *restClientGetter) ToRESTMapper() (meta.RESTMapper, error) {
	disco, err := g.ToDiscoveryClient()
	if err != nil {
		return nil, err
	}
	return restmapper.NewDeferredDiscoveryRESTMapper(disco), nil
}

func (g *restClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{}, &clientcmd.ConfigOverrides{})
}
