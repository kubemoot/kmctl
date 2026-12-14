package install

// Menu values.
const (
	choiceOllama = "ollama"
)

// Context names.
const (
	contextDockerDesktop = "docker-desktop"
)

// Names.
const (
	crdVersion      = "v1alpha1"
	operatorRelease = "kubemoot-operator"
)

// Manifest and API fields.
const (
	fieldEndpoint = "endpoint"
	fieldModel    = "model"
	fieldName     = "name"
)

// --model-server values.
const (
	flagCPU = "cpu"
)

// Command-line words.
const (
	flagNamespace = "--namespace"
	outputName    = "name"
)

// runtime.GOOS values.
const (
	goosDarwin  = "darwin"
	goosLinux   = "linux"
	goosWindows = "windows"
)

// Memory sources.
const (
	memorySourceCluster = "cluster"
	memorySourceDocker  = "docker"
)

// Question ids.
const (
	questionModel       = "model"
	questionModelServer = "model-server"
)

// Record values.
const (
	recordTrue = "true"
)

// Tool names.
const (
	toolDocker  = "docker"
	toolHelm    = "helm"
	toolKind    = "kind"
	toolKubectl = "kubectl"
)

// Uninstall actions.
const (
	verbDeleteKindCluster = "delete-kind-cluster"
	verbDeleteMoot        = "delete-moot"
	verbForgetRecord      = "forget-record"
)

// Names in manifests and on the command line.
const (
	fieldKind   = "kind"
	kindNetwork = "kind" // the Docker network kind puts its nodes on
	flagValues  = "--values"
	flagSet     = "--set"
)

// Manifest field names.
const (
	fieldAPIVersion = "apiVersion"
	fieldMetadata   = "metadata"
	fieldNamespace  = "namespace"
)

// Pod condition and waiting-reason words.
const (
	condReady        = "Ready"
	condTrue         = "True"
	reasonPodInit    = "PodInitializing"
	verbDeleteOllama = "delete-ollama-model"
	verbHelmShow     = "show"
)

// productName is what the person calls the thing being installed.
const productName = "Kubemoot"

// isDockerDesktop says the target is Docker Desktop's Kubernetes: the context named docker-desktop, or (desktopNodes)
// a cluster whose nodes are named desktop-*. Every place that treats it specially asks this one question.
func isDockerDesktop(contextName string, desktopNodes bool) bool {
	return contextName == contextDockerDesktop || desktopNodes
}

// The flags helm and kubectl take in the install and the uninstall.
const (
	flagInstall        = "--install"
	flagCreateNS       = "--create-namespace"
	flagWait           = "--wait"
	flagTimeout        = "--timeout"
	flagTimeoutEq      = "--timeout="
	flagIgnoreNotFound = "--ignore-not-found"
	secretNATSTrust    = "kubemoot-nats-trust"
)
