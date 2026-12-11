// Package deploy reads the workloads a connector chart or operator manifest deploys.
package deploy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	connectorAPIVersion    = "otilm.com/v1alpha1"
	connectorKind          = "Connector"
	ConnectorContainerName = "connector"
	// defaultServicePort is the port the operator's Connector CRD defaults
	// spec.service.port to.
	defaultServicePort = 8080
)

// Container is what the standard compares of one container.
type Container struct {
	Name            string
	ImageRepository string // the image reference without tag and digest
	Ports           []int32
	Requests        map[string]string
	Limits          map[string]string
	Init            bool // listed under initContainers
	Workload        int  // index of the rendered workload the container belongs to
}

type resources struct {
	Requests map[string]string `yaml:"requests"`
	Limits   map[string]string `yaml:"limits"`
}

type podContainer struct {
	Name      string    `yaml:"name"`
	Image     string    `yaml:"image"`
	Resources resources `yaml:"resources"`
	Ports     []struct {
		ContainerPort int32 `yaml:"containerPort"`
	} `yaml:"ports"`
}

type document struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Spec       struct {
		Template struct {
			Spec struct {
				Containers     []podContainer `yaml:"containers"`
				InitContainers []podContainer `yaml:"initContainers"`
			} `yaml:"spec"`
		} `yaml:"template"`
	} `yaml:"spec"`
}

// FromRendered returns the containers of every Deployment and StatefulSet in
// the output of helm template, workload by workload: the main containers, then
// the init containers, which include native sidecars. Each container carries
// the index of its workload.
func FromRendered(manifests []byte) ([]Container, error) {
	dec := yaml.NewDecoder(bytes.NewReader(manifests))
	var containers []Container
	workloads := 0
	for {
		var doc document
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("read rendered chart: %w", err)
		}
		if doc.Kind != "Deployment" && doc.Kind != "StatefulSet" {
			continue
		}
		for _, c := range doc.Spec.Template.Spec.Containers {
			containers = append(containers, toContainer(c, false, workloads))
		}
		for _, c := range doc.Spec.Template.Spec.InitContainers {
			containers = append(containers, toContainer(c, true, workloads))
		}
		workloads++
	}
	if workloads == 0 {
		return nil, errors.New("the rendered chart has no Deployment or StatefulSet")
	}
	return containers, nil
}

func toContainer(c podContainer, init bool, workload int) Container {
	container := Container{
		Workload:        workload,
		Name:            c.Name,
		ImageRepository: imageRepository(c.Image),
		Requests:        c.Resources.Requests,
		Limits:          c.Resources.Limits,
		Init:            init,
	}
	for _, p := range c.Ports {
		container.Ports = append(container.Ports, p.ContainerPort)
	}
	return container
}

type connectorManifest struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Spec       struct {
		Image struct {
			Registry   string `yaml:"registry"`
			Repository string `yaml:"repository"`
			Name       string `yaml:"name"`
		} `yaml:"image"`
		Service *struct {
			Port *int32 `yaml:"port"`
		} `yaml:"service"`
		Resources resources `yaml:"resources"`
	} `yaml:"spec"`
}

// FromConnectorManifest returns the one container of an operator Connector
// resource, named ConnectorContainerName. Its image repository joins the
// non-empty spec.image registry, repository and name with "/", as the operator
// does, and a spec.service without a port has the CRD's default port.
// Placeholders in other fields are ignored. Every document of the manifest
// must parse; the first is the Connector.
func FromConnectorManifest(manifest []byte) ([]Container, error) {
	dec := yaml.NewDecoder(bytes.NewReader(manifest))
	var m connectorManifest
	if err := dec.Decode(&m); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read operator manifest: %w", err)
	}
	for {
		var rest yaml.Node
		if err := dec.Decode(&rest); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("read operator manifest: %w", err)
		}
	}
	if m.APIVersion != connectorAPIVersion || m.Kind != connectorKind {
		return nil, fmt.Errorf("the manifest is a %s of %s, want a %s of %s", m.Kind, m.APIVersion, connectorKind, connectorAPIVersion)
	}
	var segments []string
	for _, s := range []string{m.Spec.Image.Registry, m.Spec.Image.Repository, m.Spec.Image.Name} {
		if s != "" {
			segments = append(segments, s)
		}
	}
	c := Container{
		Name:            ConnectorContainerName,
		ImageRepository: strings.Join(segments, "/"),
		Requests:        m.Spec.Resources.Requests,
		Limits:          m.Spec.Resources.Limits,
	}
	if svc := m.Spec.Service; svc != nil {
		port := int32(defaultServicePort)
		if svc.Port != nil {
			port = *svc.Port
		}
		c.Ports = []int32{port}
	}
	return []Container{c}, nil
}

// imageRepository drops the digest and the tag of an image reference. A colon
// before the last slash belongs to the registry host, not to a tag.
func imageRepository(image string) string {
	if i := strings.Index(image, "@"); i >= 0 {
		image = image[:i]
	}
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		image = image[:i]
	}
	return image
}
