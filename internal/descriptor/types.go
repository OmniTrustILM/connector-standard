// Package descriptor reads and validates connector.yaml.
package descriptor

import "go.yaml.in/yaml/v3"

// FileName is the name of the descriptor at the root of a connector repository.
const FileName = "connector.yaml"

type Descriptor struct {
	APIVersion string   `yaml:"apiVersion"`
	Kind       string   `yaml:"kind"`
	Metadata   Metadata `yaml:"metadata"`
	Spec       Spec     `yaml:"spec"`
}

type Metadata struct {
	ID          string   `yaml:"id"`
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Vendor      string   `yaml:"vendor"`
	License     string   `yaml:"license"`
	Owner       Owner    `yaml:"owner"`
	Support     string   `yaml:"support"`
	Icon        string   `yaml:"icon"`
	Keywords    []string `yaml:"keywords"`
	Lifecycle   string   `yaml:"lifecycle"`
	ReplacedBy  string   `yaml:"replacedBy"`
	Repository  string   `yaml:"repository"`
}

type Owner struct {
	Team string `yaml:"team"`
}

type Spec struct {
	Capabilities  Capabilities  `yaml:"capabilities"`
	Compatibility Compatibility `yaml:"compatibility"`
	Registration  Registration  `yaml:"registration"`
	Requirements  Requirements  `yaml:"requirements"`
	Operations    Operations    `yaml:"operations"`
	Sizing        *Sizing       `yaml:"sizing"`
	Docs          Docs          `yaml:"docs"`
	Deployment    Deployment    `yaml:"deployment"`
}

type Capabilities struct {
	V1 *V1 `yaml:"v1,omitempty" json:"v1,omitempty"`
	V2 *V2 `yaml:"v2,omitempty" json:"v2,omitempty"`
}

type V1 struct {
	FunctionGroups []FunctionGroup `yaml:"functionGroups" json:"functionGroups"`
}

type FunctionGroup struct {
	Code  string   `yaml:"code" json:"code"`
	Kinds []string `yaml:"kinds" json:"kinds"`
}

type V2 struct {
	Interfaces []Interface `yaml:"interfaces" json:"interfaces"`
}

type Interface struct {
	Code     string   `yaml:"code" json:"code"`
	Version  string   `yaml:"version" json:"version"`
	Features []string `yaml:"features" json:"features"`
}

type Compatibility struct {
	Platform      string   `yaml:"platform"`
	Operator      string   `yaml:"operator"`
	Kubernetes    string   `yaml:"kubernetes"`
	Architectures []string `yaml:"architectures"`
	Targets       []Target `yaml:"targets"`
}

type Target struct {
	Name       string   `yaml:"name"`
	Versions   string   `yaml:"versions"`
	Editions   []string `yaml:"editions"`
	TestedWith []string `yaml:"testedWith"`
	Notes      string   `yaml:"notes"`
}

type Registration struct {
	DefaultName string   `yaml:"defaultName"`
	AuthTypes   []string `yaml:"authTypes"`
}

type Requirements struct {
	Database bool   `yaml:"database"`
	Egress   string `yaml:"egress"`
}

type Operations struct {
	MultipleReplicas *bool    `yaml:"multipleReplicas"`
	Rollout          string   `yaml:"rollout"`
	Upgrade          string   `yaml:"upgrade"`
	DurableSecrets   []string `yaml:"durableSecrets"`
}

type Sizing struct {
	Basis      string           `yaml:"basis"`
	Replicas   Replicas         `yaml:"replicas"`
	Containers []Container      `yaml:"containers"`
	Host       *Host            `yaml:"host"`
	Storage    Storage          `yaml:"storage"`
	Database   *SizingDatabase  `yaml:"database"`
	ScalesWith string           `yaml:"scalesWith"`
	Profiles   []map[string]any `yaml:"profiles"`
	Notes      string           `yaml:"notes"`
}

type Replicas struct {
	Minimum          int  `yaml:"minimum"`
	HighAvailability *int `yaml:"highAvailability"`
}

type Container struct {
	Name     string            `yaml:"name"`
	Requests map[string]string `yaml:"requests"`
	Limits   map[string]string `yaml:"limits"`
}

type Host struct {
	CPU    *string `yaml:"cpu"`
	Memory *string `yaml:"memory"`
	Disk   *string `yaml:"disk"`
	OS     string  `yaml:"os"`
}

type Storage struct {
	Ephemeral  *string `yaml:"ephemeral"`
	Persistent *string `yaml:"persistent"`
}

type SizingDatabase struct {
	Initial *string `yaml:"initial"`
}

type Docs struct {
	Path       string `yaml:"path"`
	Visibility string `yaml:"visibility"`
}

type Deployment struct {
	Kubernetes *Kubernetes `yaml:"kubernetes"`
	External   *External   `yaml:"external"`
}

type Kubernetes struct {
	Image           string      `yaml:"image"`
	CompanionImages []string    `yaml:"companionImages"`
	Chart           Chart       `yaml:"chart"`
	Operator        Operator    `yaml:"operator"`
	Port            int         `yaml:"port"`
	Parameters      []Parameter `yaml:"parameters"`
}

type Chart struct {
	Name string `yaml:"name"`
	Path string `yaml:"path"`
}

type Operator struct {
	Manifest string `yaml:"manifest"`
}

type Parameter struct {
	Name        string `yaml:"name"`
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
	Type        string `yaml:"type"`
	Default     any    `yaml:"default"`
	Required    bool   `yaml:"required"`
	Secret      bool   `yaml:"secret"`
	Advanced    bool   `yaml:"advanced"`
	Group       string `yaml:"group"`
	Bind        Bind   `yaml:"bind"`
	// HasDefault reports whether the decoded parameter has a default key,
	// even one whose value is null.
	HasDefault bool `yaml:"-"`
}

// UnmarshalYAML decodes a parameter and records whether it has a default key.
func (p *Parameter) UnmarshalYAML(node *yaml.Node) error {
	type plain Parameter
	if err := node.Decode((*plain)(p)); err != nil {
		return err
	}
	p.HasDefault = hasKey(node, "default")
	return nil
}

// hasKey reports whether the mapping node holds key, also through aliases
// and merge keys (<<), as a decoder would see it.
func hasKey(node *yaml.Node, key string) bool {
	switch node.Kind {
	case yaml.AliasNode:
		return hasKey(node.Alias, key)
	case yaml.SequenceNode:
		for _, item := range node.Content {
			if hasKey(item, key) {
				return true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			k := node.Content[i]
			if k.Value == key || (k.ShortTag() == "!!merge" && hasKey(node.Content[i+1], key)) {
				return true
			}
		}
	}
	return false
}

// Bind is where a parameter's value goes. Kubernetes parameters use Env,
// SecretRef, SecretFile and Image; host parameters use Env, ConfigKey,
// SecretStore and SecretFile. The schema decides which are allowed where.
type Bind struct {
	Env         string       `yaml:"env"`
	SecretRef   *SecretRef   `yaml:"secretRef"`
	SecretFile  *SecretFile  `yaml:"secretFile"`
	Image       *ImageBind   `yaml:"image"`
	ConfigKey   *ConfigKey   `yaml:"configKey"`
	SecretStore *SecretStore `yaml:"secretStore"`
}

type SecretRef struct {
	Name string `yaml:"name"`
	Key  string `yaml:"key"`
}

type SecretFile struct {
	Path string `yaml:"path"`
}

type ImageBind struct {
	Container string `yaml:"container"`
}

// ConfigKey is a key in the connector's configuration file on the host.
type ConfigKey struct {
	Key  string `yaml:"key"`
	File string `yaml:"file"`
}

// SecretStore is an entry in the host operating system's secret store.
type SecretStore struct {
	Name string `yaml:"name"`
}

type External struct {
	Description  string      `yaml:"description"`
	Port         int         `yaml:"port"`
	Parameters   []Parameter `yaml:"parameters"`
	Requirements []string    `yaml:"requirements"`
	Artifacts    []Artifact  `yaml:"artifacts"`
	Docs         string      `yaml:"docs"`
}

type Artifact struct {
	Name   string `yaml:"name"`
	Type   string `yaml:"type"`
	OS     string `yaml:"os"`
	URL    string `yaml:"url"`
	Arch   string `yaml:"arch"`
	SHA256 string `yaml:"sha256"`
	Signed bool   `yaml:"signed"`
}
