package cmd

import "github.com/kubemoot/kmoot/internal/selfcmd"

// Command words.
const (
	aliasAgents = "agents"
	cmdAgent    = "agent"
	cmdCrew     = "crew"
	cmdList     = "list"
)

// Annotation and query values.
const (
	annotationTrue = "true"
	queryTrue      = "true"
)

// Flag names.
const (
	flagCrew  = "crew"
	flagModel = "model"
	flagMode  = "mode"
)

// Table headers.
const (
	headerType = "TYPE"
)

// Object keys of a manifest.
const (
	keyAPIVersion = "apiVersion"
	keyKind       = "kind"
	keyMetadata   = "metadata"
	keySpec       = "spec"
)

// Resource nouns in messages.
const (
	nounAgent = "agent"
	nounCrew  = "crew"
)

// Gateway path segments.
const (
	pathCrews        = "crews"
	pathMemory       = "memory"
	pathMemoryImport = "memory-import"
	pathNamespaces   = "namespaces"
)

// Fitness run phases.
const (
	phaseError  = "Error"
	phaseFailed = "Failed"
)

// Program.
const (
	programName = "kmoot"
	// pluginDisplayName is how help, usage and errors name the root command: kubectl runs the plugin as `kubectl kmoot`.
	pluginDisplayName = selfcmd.Program
)

// Resource names.
const (
	resourceCrews = "crews"
	resourceModel = "model"
)

// Verbs.
const (
	verbDelete = "delete"
	verbStop   = "stop"
)
