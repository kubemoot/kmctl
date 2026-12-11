package install

import (
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/kubemoot/kmctl/internal/accel"
)

// Deps is everything the install touches outside its own logic. Real returns the real ones; tests
// fill in fakes.
type Deps struct {
	Run      Runner
	Kube     Kube
	GOOS     string
	ReadFile func(string) ([]byte, error)
	// Log records failed commands with their whole output; nil when nothing is recorded.
	Log *CommandLog
	// DockerConfig is the path of Docker's config.json, where its credential helper is named ("" when unknown).
	DockerConfig string
	Have         func(tool string) bool
	HTTP         *http.Client
	// Releases reads the Kubemoot releases and downloads their assets; Verifier checks their signature.
	Releases *Releases
	Verifier Verifier
	Sleep    func(time.Duration)
	Now      func() time.Time
	// StateDir is where the record of each install lives.
	StateDir string
	// TempDir makes a private directory for the pinned kubeconfig and downloads; the caller removes it.
	TempDir func() (string, error)
	// Accel runs the commands that find the accelerator (nvidia-smi, sysctl).
	Accel accel.Runner
	// LocalAddrs lists this machine's own addresses (the network interfaces' when nil); a test sets it.
	// NativeMemory reads the free and total physical memory on Windows (GlobalMemoryStatusEx when nil); a test sets it.
	NativeMemory func() (freeMiB, totalMiB int64, err error)
	LocalAddrs   func() []string
	// ConfigDir is kmctl's directory under the user's config directory: it holds the model file.
	ConfigDir string
	// Command names kmctl in the commands the install prints; the PATH and the running binary decide when nil.
	Command func() string
	// Perm gives a random order of n positions (rand.Perm when nil); a test sets it.
	Perm func(n int) []int
}

func (d *Deps) perm() func(int) []int {
	if d.Perm != nil {
		return d.Perm
	}
	return rand.Perm
}

// ModelFileName is the file the install writes the model server and model into.
const ModelFileName = "model.yaml"

// ModelFilePath is where the install writes the model server and model it applies.
func (d *Deps) ModelFilePath() string { return filepath.Join(d.ConfigDir, ModelFileName) }

// RealDeps wires the real machine. kube is the kubeconfig source (the --kubeconfig flag).
func RealDeps(kube Kube) *Deps {
	configDir := filepath.Dir(DefaultStateDir(os.Getenv, os.UserHomeDir))
	log := NewCommandLog(filepath.Join(configDir, "logs"), time.Now)
	return &Deps{
		Log:          log,
		Run:          &ExecRunner{Log: log},
		Kube:         kube,
		GOOS:         runtime.GOOS,
		ReadFile:     os.ReadFile,
		Have:         func(tool string) bool { _, err := exec.LookPath(tool); return err == nil },
		HTTP:         &http.Client{Timeout: 3 * time.Second},
		Releases:     NewReleases(),
		Verifier:     &SigstoreVerifier{},
		Sleep:        time.Sleep,
		Now:          time.Now,
		StateDir:     DefaultStateDir(os.Getenv, os.UserHomeDir),
		TempDir:      func() (string, error) { return os.MkdirTemp("", "kmctl-install-") },
		Accel:        accel.ExecRunner{},
		ConfigDir:    filepath.Dir(DefaultStateDir(os.Getenv, os.UserHomeDir)),
		DockerConfig: dockerConfigPath(os.Getenv, os.UserHomeDir),
	}
}

// dockerConfigPath is Docker's config.json: under DOCKER_CONFIG, else ~/.docker.
func dockerConfigPath(getenv func(string) string, home func() (string, error)) string {
	if dir := getenv("DOCKER_CONFIG"); dir != "" {
		return filepath.Join(dir, "config.json")
	}
	h, err := home()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".docker", "config.json")
}

// DefaultStateDir is the directory the shell quickstart also records into, so the two read each
// other's records: KUBEMOOT_QUICKSTART_STATE_DIR, else $XDG_CONFIG_HOME or ~/.config, then
// kubemoot/quickstart.
func DefaultStateDir(getenv func(string) string, home func() (string, error)) string {
	if dir := getenv("KUBEMOOT_QUICKSTART_STATE_DIR"); dir != "" {
		return dir
	}
	base := getenv("XDG_CONFIG_HOME")
	if base == "" {
		h, err := home()
		if err != nil {
			return ""
		}
		base = filepath.Join(h, ".config")
	}
	return filepath.Join(base, "kubemoot", "quickstart")
}
