package hostagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// DNSSetupFile is where an install leaves the DNS provider it was given for
// its base domain. At install there is no database to keep it in: the first
// account, whose organization owns the domain, is registered later. The API
// takes it then, as it creates the domain, and removes the file.
//
// It holds the token, so it is readable by root only.
const DNSSetupFile = "inbox/dns-setup.json"

// DNSSetup is a base domain whose records the install already wrote through a
// provider. The IDs are minted at install, and the rows the API creates take
// them: the records are marked with the domain's, and the token Caddy reads is
// kept under the provider's.
type DNSSetup struct {
	Domain     string   `json:"domain"`
	DomainID   string   `json:"domain_id"`
	ProviderID string   `json:"provider_id"`
	Kind       string   `json:"kind"`
	Token      string   `json:"token"`
	Zones      []string `json:"zones"`
}

// DNSRecordComment marks the records written for a domain, so only those are
// ever changed or removed.
func DNSRecordComment(domainID string) string { return "meshploy:" + domainID }

// Validate checks a setup the way a snapshot is checked: its IDs become file
// names and its domain a line in the Caddyfile.
func (d DNSSetup) Validate() error {
	if err := validEdgeName(d.Domain); err != nil {
		return fmt.Errorf("base domain %q: %w", d.Domain, err)
	}
	if !uuidPattern.MatchString(d.DomainID) || !uuidPattern.MatchString(d.ProviderID) {
		return errors.New("DNS setup's IDs are not UUIDs")
	}
	if !slices.Contains(edgeDNSProviderKinds, d.Kind) {
		return fmt.Errorf("unknown DNS provider kind %q", d.Kind)
	}
	if d.Token == "" {
		return errors.New("DNS setup has no token")
	}
	return nil
}

// WriteDNSSetup leaves a setup for the API. Used by the installer.
func WriteDNSSetup(hostDir string, d DNSSetup) error {
	if err := d.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return Local(hostDir).Put(DNSSetupFile, data, true)
}

// ReadDNSSetup returns the setup left for domain, or nil when there is none or
// it is for another domain: one an earlier install asked for and nobody
// registered on.
func ReadDNSSetup(hostDir, domain string) (*DNSSetup, error) {
	data, _, err := Local(hostDir).Read(DNSSetupFile, MaxEdgeSnapshotBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var d DNSSetup
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("DNS setup file is not readable: %w", err)
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	if d.Domain != domain {
		return nil, nil
	}
	return &d, nil
}

// RemoveDNSSetup deletes the setup, once the API has it or the install is
// arranged another way.
func RemoveDNSSetup(hostDir string) error {
	err := os.Remove(filepath.Join(hostDir, filepath.FromSlash(DNSSetupFile)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
