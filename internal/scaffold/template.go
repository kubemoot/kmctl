package scaffold

import (
	"fmt"
	"regexp"
)

// The starter templates (--template). A new crew is one coordinator; the Kubernetes-reading starter,
// with its agents, stays available as a template and is never the default. A template is the shape
// of the scaffold; the CrewArchetype a crew runs on is the separate --archetype.
const (
	// TemplateCoordinator is a crew of one coordinator, which answers from its own knowledge until
	// agents are added (kubectl kmoot agent add).
	TemplateCoordinator = "coordinator"
	// TemplateKubernetesReader is the read-only guide to its own namespace: a coordinator and one
	// to MaxMembers agents, a Kubernetes MCP server and a fitness suite.
	TemplateKubernetesReader = "kubernetes-reader"
)

// Templates are the values --template takes.
var Templates = []string{TemplateCoordinator, TemplateKubernetesReader}

// DefaultArchetype is the CrewArchetype a scaffolded crew names in spec.archetype.name.
const DefaultArchetype = "panel"

// maxArchetypeName is the longest CrewArchetype name: a DNS-1123 subdomain allows 253 characters.
const maxArchetypeName = 253

// archetypeNamePattern is a DNS-1123 subdomain: dot-separated labels of lowercase letters, digits and
// hyphens, each starting and ending with a letter or digit. A label is matched without nested
// quantifiers, so the match cannot backtrack badly.
var archetypeNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)

// ArchetypeOrDefault is the CrewArchetype the crew names: the option, or panel when it is empty.
func (o Options) ArchetypeOrDefault() string {
	if o.Archetype == "" {
		return DefaultArchetype
	}
	return o.Archetype
}

// CheckArchetype reports whether name can name a CrewArchetype: a DNS-1123 name.
func CheckArchetype(name string) error {
	if name == "" || len(name) > maxArchetypeName || !archetypeNamePattern.MatchString(name) {
		return fmt.Errorf("the archetype %q names a CrewArchetype, so it must be a DNS-1123 name: lowercase letters, digits, hyphens and dots, starting and ending with a letter or digit, at most %d characters (--template picks the scaffold shape)", name, maxArchetypeName)
	}
	return nil
}

// TemplateName is the template the options select. An empty Template is the coordinator crew,
// except that a starter size (Members above zero) names the Kubernetes-reading starter, which is
// the only template that has members.
func (o Options) TemplateName() string {
	switch {
	case o.Template != "":
		return o.Template
	case o.Members > 0:
		return TemplateKubernetesReader
	}
	return TemplateCoordinator
}

// validateTemplate checks the template and the size that goes with it.
func (o Options) validateTemplate() error {
	switch o.TemplateName() {
	case TemplateCoordinator:
		if o.Members != 0 {
			return fmt.Errorf("a coordinator crew has no agents to size (got --members %d); use --template=%s for the starter crew, or add agents with kubectl kmoot agent add", o.Members, TemplateKubernetesReader)
		}
	case TemplateKubernetesReader:
		if o.Members < 1 || o.Members > MaxMembers {
			return fmt.Errorf("the starter crew has 1 to %d agents (got %d); add more agents by hand once it runs", MaxMembers, o.Members)
		}
	default:
		return fmt.Errorf("unknown template %q: choose one of %v", o.Template, Templates)
	}
	return nil
}

// validateArchetype checks the CrewArchetype's name. A template's name is refused with a pointer to
// --template: --archetype used to pick the shape, and a template name would otherwise pass as a
// CrewArchetype no cluster has.
func (o Options) validateArchetype() error {
	if contains(Templates, o.Archetype) {
		return fmt.Errorf("--archetype names the CrewArchetype the crew runs on; %q is a scaffold template, so use --template=%s", o.Archetype, o.Archetype)
	}
	return CheckArchetype(o.ArchetypeOrDefault())
}
