package scaffold

import "fmt"

// The starter archetypes. A new crew is one coordinator; the Kubernetes-reading starter, with its
// specialists, stays available as an archetype and is never the default.
const (
	// ArchetypeCoordinator is a crew of one coordinator, which answers from its own knowledge until
	// agents are added (kmctl agent add).
	ArchetypeCoordinator = "coordinator"
	// ArchetypeKubernetesReader is the read-only guide to its own namespace: a coordinator and one
	// to MaxMembers specialists, a Kubernetes MCP server and a fitness suite.
	ArchetypeKubernetesReader = "kubernetes-reader"
)

// Archetypes are the values --archetype takes.
var Archetypes = []string{ArchetypeCoordinator, ArchetypeKubernetesReader}

// ArchetypeName is the archetype the options select. An empty Archetype is the coordinator crew,
// except that a starter size (Members above zero) names the Kubernetes-reading starter, which is
// the only archetype that has members.
func (o Options) ArchetypeName() string {
	switch {
	case o.Archetype != "":
		return o.Archetype
	case o.Members > 0:
		return ArchetypeKubernetesReader
	}
	return ArchetypeCoordinator
}

// validateArchetype checks the archetype and the size that goes with it.
func (o Options) validateArchetype() error {
	switch o.ArchetypeName() {
	case ArchetypeCoordinator:
		if o.Members != 0 {
			return fmt.Errorf("a coordinator crew has no specialists to size (got --members %d); use --archetype=%s for the starter crew, or add agents with kmctl agent add", o.Members, ArchetypeKubernetesReader)
		}
	case ArchetypeKubernetesReader:
		if o.Members < 1 || o.Members > MaxMembers {
			return fmt.Errorf("the starter crew has 1 to %d specialists (got %d); add more agents by hand once it runs", MaxMembers, o.Members)
		}
	default:
		return fmt.Errorf("unknown archetype %q: choose one of %v", o.Archetype, Archetypes)
	}
	return nil
}
