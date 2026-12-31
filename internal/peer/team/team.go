// Package team runs a lead peer that asks for other peers. The lead only
// writes requests; peer starts what the operator's team file allows.
package team

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

const (
	maxFileBytes = 32 << 10
	minStarts    = 3
	maxStarts    = 32

	// LeadName is what the lead is called in reports. No member may use it.
	LeadName = "lead"
)

// Member is one job on the team: how it runs, on which seat, under which role.
type Member struct {
	Name string `yaml:"-" json:"name"`
	Run  string `yaml:"run" json:"run"`
	Seat string `yaml:"seat" json:"seat"`
	Role string `yaml:"role" json:"role"`
}

// Team is a team file. Starts is the most peers the whole run may start,
// counting every turn the lead takes.
type Team struct {
	Name        string            `yaml:"name" json:"name"`
	Description string            `yaml:"description" json:"description"`
	Starts      int               `yaml:"starts" json:"starts"`
	Lead        Member            `yaml:"lead" json:"lead"`
	Members     map[string]Member `yaml:"members" json:"members"`
}

// Load reads teams/<name>.yaml from the operator's config folder.
func Load(dir, name string) (*Team, error) {
	if !role.ValidName(name) {
		return nil, fmt.Errorf("team name %q: use lowercase letters, digits and hyphens, starting with a letter", name)
	}
	path := filepath.Join(dir, "teams", name+".yaml")
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no team named %q. To add it, write %s", name, path)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	t, err := Parse(raw)
	if err == nil && t.Name != name {
		err = fmt.Errorf("name is %q; it must match the file name", t.Name)
	}
	if err != nil {
		return nil, &role.LoadError{Path: path, Err: err}
	}
	return t, nil
}

// Parse reads a team file. Every setting is required and unknown ones are
// refused, as in a role file.
func Parse(raw []byte) (*Team, error) {
	if len(raw) > maxFileBytes {
		return nil, fmt.Errorf("larger than %d bytes", maxFileBytes)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	t := &Team{}
	if err := dec.Decode(t); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one YAML document")
	}
	if !role.ValidName(t.Name) || strings.TrimSpace(t.Description) == "" {
		return nil, errors.New("name and description are required")
	}
	if t.Starts < minStarts || t.Starts > maxStarts {
		return nil, fmt.Errorf("starts must be %d to %d", minStarts, maxStarts)
	}
	if len(t.Members) == 0 {
		return nil, errors.New("members is empty")
	}
	t.Lead.Name = LeadName
	if t.Lead.Run == "" {
		t.Lead.Run = "ask"
	}
	if t.Lead.Run != "ask" {
		return nil, errors.New("lead: run must be ask")
	}
	if err := t.Lead.validate(); err != nil {
		return nil, err
	}
	for name, m := range t.Members {
		if !role.ValidName(name) || name == LeadName {
			return nil, fmt.Errorf("%q cannot be a member's name", name)
		}
		m.Name = name
		if err := m.validate(); err != nil {
			return nil, err
		}
		t.Members[name] = m
	}
	return t, nil
}

func (m *Member) validate() error {
	m.Seat = seats.Canonical(m.Seat)
	if m.Run != "ask" && m.Run != "hire" {
		return fmt.Errorf("%s: run must be ask or hire", m.Name)
	}
	if m.Seat == "" || !role.ValidName(m.Role) {
		return fmt.Errorf("%s: seat and role are required", m.Name)
	}
	return nil
}

// All returns the lead, then the members by name.
func (t *Team) All() []Member {
	all := []Member{t.Lead}
	for _, name := range t.names() {
		all = append(all, t.Members[name])
	}
	return all
}

func (t *Team) names() []string {
	names := make([]string, 0, len(t.Members))
	for name := range t.Members {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
