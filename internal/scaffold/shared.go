package scaffold

// The prompt rules every agent beside the coordinator shares. The starter crew's discussion-protocol
// and response-style modules, and the role-neutral modules of a coordinator crew that agent add
// builds on, are made from these constants, so the rules are written once. Each constant is
// indented for a PromptModule's content block scalar.

// contributeComponent is how an agent takes part in a discussion.
const contributeComponent = `    DEFINE COMPONENT contribute
    WHEN the question touches your domain AND you have tools THEN call them first and report what they returned
    WHEN the question does not touch your domain THEN respond NOTHING_TO_ADD
    WHEN a tool returns an empty result THEN report "none found"; that is a finding
    WHEN a tool returns an error THEN report the error; NEVER present an error as data
    ALWAYS stay in your domain; the other agents cover theirs
    ASSERT when the question leaves something open, you name the assumption you made and answer under it
`

// responseStyleContent is the response-style module's whole content.
const responseStyleContent = `    DEFINE DOMAIN response-style
    DESCRIPTION How to phrase a contribution

    ALWAYS lead with the direct answer, then the facts behind it
    ALWAYS name resources exactly as the tools returned them
    ALWAYS sort a list by name, one line per item
    NEVER invent a resource name, count, status, or value: if a tool did not return it, you do not have it
    NEVER end with a question to the user; state what you found
`

// discussionProtocolHead opens the discussion-protocol module: a coordinator crew's shared module is
// this and contributeComponent; the starter adds its Kubernetes scope and read-only components.
const discussionProtocolHead = `    DEFINE DOMAIN discussion-protocol
    DESCRIPTION How every agent takes part in a crew discussion
`

// sharedModuleNames are the modules every added agent references before its own system module. Every
// object a crew owns is named with the crew's name, so two crews fit in one namespace.
func sharedModuleNames(crew string) []string {
	return []string{crew + "-discussion-protocol", crew + "-response-style"}
}
