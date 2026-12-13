// Package catalog reads and validates the records of a connector catalog.
package catalog

import "github.com/OmniTrustILM/connector-standard/internal/descriptor"

// ReleaseManifest is products/<publisher>/<id>/releases/<version>.yaml.
type ReleaseManifest struct {
	APIVersion   string         `yaml:"apiVersion" json:"apiVersion"`
	Kind         string         `yaml:"kind" json:"kind"`
	Publisher    string         `yaml:"publisher" json:"publisher"`
	ID           string         `yaml:"id" json:"id"`
	Version      string         `yaml:"version" json:"version"`
	Source       Source         `yaml:"source" json:"source"`
	Descriptor   map[string]any `yaml:"descriptor" json:"descriptor"`
	Icon         *Icon          `yaml:"icon,omitempty" json:"icon,omitempty"`
	Artifacts    Artifacts      `yaml:"artifacts" json:"artifacts"`
	Signatures   Signatures     `yaml:"signatures" json:"signatures"`
	Docs         Docs           `yaml:"docs" json:"docs"`
	ReleaseNotes string         `yaml:"releaseNotes,omitempty" json:"releaseNotes,omitempty"`
	Changes      []Change       `yaml:"changes,omitempty" json:"changes,omitempty"`
	CreatedBy    string         `yaml:"createdBy" json:"createdBy"`
}

type Source struct {
	Repository string `yaml:"repository" json:"repository"`
	Commit     string `yaml:"commit" json:"commit"`
	Tag        string `yaml:"tag,omitempty" json:"tag,omitempty"`
	Date       string `yaml:"date" json:"date"`
	Visibility string `yaml:"visibility" json:"visibility"`
}

type Icon struct {
	MediaType string `yaml:"mediaType" json:"mediaType"`
	Data      string `yaml:"data" json:"data"`
}

type Artifacts struct {
	Chart            *Chart             `yaml:"chart,omitempty" json:"chart,omitempty"`
	Image            *Image             `yaml:"image,omitempty" json:"image,omitempty"`
	CompanionImages  []CompanionImage   `yaml:"companionImages,omitempty" json:"companionImages,omitempty"`
	OperatorManifest *OperatorManifest  `yaml:"operatorManifest,omitempty" json:"operatorManifest,omitempty"`
	External         []ExternalArtifact `yaml:"external,omitempty" json:"external,omitempty"`
}

type Chart struct {
	Ref     string `yaml:"ref" json:"ref"`
	Version string `yaml:"version" json:"version"`
	Digest  string `yaml:"digest" json:"digest"`
}

// Name returns os/arch, with /variant when p has one.
func (p Platform) Name() string {
	if p.Variant == "" {
		return p.OS + "/" + p.Arch
	}
	return p.OS + "/" + p.Arch + "/" + p.Variant
}

type Image struct {
	Ref       string     `yaml:"ref" json:"ref"`
	Tag       string     `yaml:"tag" json:"tag"`
	Digest    string     `yaml:"digest" json:"digest"`
	Platforms []Platform `yaml:"platforms" json:"platforms"`
}

type CompanionImage struct {
	Name  string `yaml:"name" json:"name"`
	Image `yaml:",inline"`
}

type Platform struct {
	OS      string `yaml:"os" json:"os"`
	Arch    string `yaml:"arch" json:"arch"`
	Variant string `yaml:"variant,omitempty" json:"variant,omitempty"`
	Digest  string `yaml:"digest" json:"digest"`
}

type OperatorManifest struct {
	Path    string `yaml:"path" json:"path"`
	SHA256  string `yaml:"sha256" json:"sha256"`
	Content string `yaml:"content" json:"content"`
}

type ExternalArtifact struct {
	Name   string `yaml:"name" json:"name"`
	URL    string `yaml:"url" json:"url"`
	SHA256 string `yaml:"sha256" json:"sha256"`
	Signed bool   `yaml:"signed" json:"signed"`
}

type Signatures struct {
	Image           *Signature           `yaml:"image,omitempty" json:"image,omitempty"`
	Chart           *Signature           `yaml:"chart,omitempty" json:"chart,omitempty"`
	CompanionImages []CompanionSignature `yaml:"companionImages,omitempty" json:"companionImages,omitempty"`
}

type Signature struct {
	KeyID string `yaml:"keyId" json:"keyId"`
}

type CompanionSignature struct {
	Name  string `yaml:"name" json:"name"`
	KeyID string `yaml:"keyId" json:"keyId"`
}

type Docs struct {
	Commit string `yaml:"commit" json:"commit"`
	Path   string `yaml:"path" json:"path"`
}

type Change struct {
	Type      string `yaml:"type" json:"type"`
	Summary   string `yaml:"summary" json:"summary"`
	Reference string `yaml:"reference,omitempty" json:"reference,omitempty"`
}

// Advisory is products/<publisher>/<id>/advisories/<number>.yaml.
type Advisory struct {
	APIVersion string   `yaml:"apiVersion" json:"apiVersion"`
	Kind       string   `yaml:"kind" json:"kind"`
	Publisher  string   `yaml:"publisher" json:"publisher"`
	ID         string   `yaml:"id" json:"id"`
	Number     int      `yaml:"number" json:"number"`
	Revision   int      `yaml:"revision" json:"revision"`
	Affects    string   `yaml:"affects" json:"affects"`
	Action     Action   `yaml:"action" json:"action"`
	Reason     string   `yaml:"reason" json:"reason"`
	Reader     []string `yaml:"reader" json:"reader"`
	Published  string   `yaml:"published" json:"published"`
}

// Action is what an advisory changes; Type selects which other fields apply.
type Action struct {
	Type          string                    `yaml:"type" json:"type"`
	Compatibility *descriptor.Compatibility `yaml:"compatibility,omitempty" json:"compatibility,omitempty"`
	Target        string                    `yaml:"target,omitempty" json:"target,omitempty"`
	TestedWith    []string                  `yaml:"testedWith,omitempty" json:"testedWith,omitempty"`
	Lifecycle     string                    `yaml:"lifecycle,omitempty" json:"lifecycle,omitempty"`
	ReplacedBy    string                    `yaml:"replacedBy,omitempty" json:"replacedBy,omitempty"`
}

// Publisher is publishers/<publisher>.yaml.
type Publisher struct {
	APIVersion   string   `yaml:"apiVersion" json:"apiVersion"`
	Kind         string   `yaml:"kind" json:"kind"`
	Publisher    string   `yaml:"publisher" json:"publisher"`
	Name         string   `yaml:"name" json:"name"`
	Repositories []string `yaml:"repositories" json:"repositories"`
	Keys         []string `yaml:"keys" json:"keys"`
	// RetiredRepositories and RetiredKeys may source and sign only releases
	// the previous index already lists.
	RetiredRepositories []RetiredRepository `yaml:"retiredRepositories,omitempty" json:"retiredRepositories,omitempty"`
	RetiredKeys         []RetiredKey        `yaml:"retiredKeys,omitempty" json:"retiredKeys,omitempty"`
	Support             string              `yaml:"support" json:"support"`
	Agreement           string              `yaml:"agreement,omitempty" json:"agreement,omitempty"`
	ApprovedBy          string              `yaml:"approvedBy" json:"approvedBy"`
	Approved            string              `yaml:"approved" json:"approved"`
}

// RetiredRepository is a source repository a publisher no longer releases from.
type RetiredRepository struct {
	Repository string `yaml:"repository" json:"repository"`
	Retired    string `yaml:"retired" json:"retired"`
}

// RetiredKey is the id of a key a publisher no longer signs with.
type RetiredKey struct {
	ID      string `yaml:"id" json:"id"`
	Retired string `yaml:"retired" json:"retired"`
}

// Catalog is catalog.yaml.
type Catalog struct {
	APIVersion string `yaml:"apiVersion" json:"apiVersion"`
	Kind       string `yaml:"kind" json:"kind"`
	Name       string `yaml:"name" json:"name"`
	Visibility string `yaml:"visibility" json:"visibility"`
}

// KeyList is keys/keys.yaml; each key's PEM is keys/<id>.pub.
type KeyList struct {
	APIVersion string `yaml:"apiVersion" json:"apiVersion"`
	Kind       string `yaml:"kind" json:"kind"`
	Keys       []Key  `yaml:"keys" json:"keys"`
}

type Key struct {
	ID         string      `yaml:"id" json:"id"`
	ValidFrom  string      `yaml:"validFrom" json:"validFrom"`
	ValidUntil string      `yaml:"validUntil,omitempty" json:"validUntil,omitempty"`
	Revoked    *Revocation `yaml:"revoked,omitempty" json:"revoked,omitempty"`
}

type Revocation struct {
	Date   string `yaml:"date" json:"date"`
	Reason string `yaml:"reason" json:"reason"`
}

// ConsentList is consent.yaml: non-public repositories allowed in a public catalog.
type ConsentList struct {
	APIVersion string    `yaml:"apiVersion" json:"apiVersion"`
	Kind       string    `yaml:"kind" json:"kind"`
	Entries    []Consent `yaml:"entries" json:"entries"`
}

type Consent struct {
	Repository string `yaml:"repository" json:"repository"`
	ApprovedBy string `yaml:"approvedBy" json:"approvedBy"`
	Date       string `yaml:"date" json:"date"`
}

// Index is index.json. Field order is the JSON output order.
type Index struct {
	APIVersion string           `yaml:"apiVersion" json:"apiVersion"`
	Kind       string           `yaml:"kind" json:"kind"`
	Catalog    string           `yaml:"catalog" json:"catalog"`
	Visibility string           `yaml:"visibility" json:"visibility"`
	Serial     int              `yaml:"serial" json:"serial"`
	Keys       []IndexKey       `yaml:"keys" json:"keys"`
	Publishers []IndexPublisher `yaml:"publishers,omitempty" json:"publishers,omitempty"`
	Products   []IndexProduct   `yaml:"products,omitempty" json:"products,omitempty"`
}

type IndexKey struct {
	ID         string      `yaml:"id" json:"id"`
	Path       string      `yaml:"path" json:"path"`
	SHA256     string      `yaml:"sha256" json:"sha256"`
	ValidFrom  string      `yaml:"validFrom" json:"validFrom"`
	ValidUntil string      `yaml:"validUntil,omitempty" json:"validUntil,omitempty"`
	Revoked    *Revocation `yaml:"revoked,omitempty" json:"revoked,omitempty"`
}

type IndexPublisher struct {
	Publisher string `yaml:"publisher" json:"publisher"`
	Path      string `yaml:"path" json:"path"`
	SHA256    string `yaml:"sha256" json:"sha256"`
}

type IndexProduct struct {
	Publisher  string          `yaml:"publisher" json:"publisher"`
	ID         string          `yaml:"id" json:"id"`
	Name       string          `yaml:"name" json:"name"`
	Support    string          `yaml:"support" json:"support"`
	Lifecycle  string          `yaml:"lifecycle" json:"lifecycle"`
	ReplacedBy string          `yaml:"replacedBy,omitempty" json:"replacedBy,omitempty"`
	Tombstone  bool            `yaml:"tombstone,omitempty" json:"tombstone,omitempty"`
	Releases   []IndexRelease  `yaml:"releases" json:"releases"`
	Advisories []IndexAdvisory `yaml:"advisories,omitempty" json:"advisories,omitempty"`
}

type IndexRelease struct {
	Version string `yaml:"version" json:"version"`
	Path    string `yaml:"path" json:"path"`
	SHA256  string `yaml:"sha256" json:"sha256"`
}

type IndexAdvisory struct {
	Number   int    `yaml:"number" json:"number"`
	Revision int    `yaml:"revision" json:"revision"`
	Path     string `yaml:"path" json:"path"`
	SHA256   string `yaml:"sha256" json:"sha256"`
}
