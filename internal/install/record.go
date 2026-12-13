package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The record is the same format the shell quickstart writes (kubemoot/quickstart/target.sh): one
// key=value line per thing the install created, under the user's config directory. It is read as
// data and never executed, and a value is accepted only when it is one the install makes, so a
// hand-edited or hostile file cannot make the uninstall delete something the install never touched.

// Record keys.
const (
	keyContext        = "context"
	keyClusterCreated = "cluster_created"
	keyKindName       = "kind_name"
	keyNamespace      = "namespace"
	keyMoot           = "moot"
	keyRelease        = "release"
	keySecret         = "secret"
	keyCRDGroup       = "crd_group"
	keyManifest       = "manifest"
	keyFingerprintUID = "fingerprint_uid"
	keyFingerprintSrv = "fingerprint_server"
	keyVersion        = "version"
	keyOptIn          = "optin"
	// The answers the install was given (the model server, its address and the model) and when it finished: a
	// rerun into a stopped install replays the answers, and into a finished one says so.
	keyAnswerServer   = "answer_model_server"
	keyAnswerEndpoint = "answer_model_endpoint"
	keyAnswerModel    = "answer_model"
	keyFinished       = "finished"
	// The model server and models the model file made, the file itself, and the models an earlier file held
	// that this install replaced.
	keyModelServer   = "modelserver"
	keyModel         = "model"
	keyModelFile     = "model_file"
	keyModelReplaced = "model_replaced"
	// The copy of a model, with its context window set, that this install created in Ollama, and the
	// address of that Ollama.
	keyModelCopy     = "model_copy"
	keyModelCopyHost = "model_copy_host"
)

// Names of what the install creates; the record accepts nothing else.
const (
	crewName       = "hello"
	crewNamespace  = "hello"
	operatorNS     = "kubemoot"
	natsNS         = "nats"
	ollamaNS       = "ollama"
	cnpgNS         = "cnpg-system"
	trustSecret    = "kubemoot/kubemoot-nats-trust"
	ollamaManifest = "ollama.yaml"
	crdGroup       = "kubemoot.ai"
	cnpgCRDGroup   = "cnpg.io"
)

var (
	contextRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/+=-]*$`)
	kindRe    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
	uidRe     = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	// objectRe is a Kubernetes object name, as a Model's is; modelRe a model's served name; fileRe a path.
	objectRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	modelRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/+-]{0,200}$`)
	fileRe   = regexp.MustCompile(`^[^\x00-\x1f]{1,1000}$`)
	serverRe = regexp.MustCompile(`^https?://[][A-Za-z0-9._:-]+(/[A-Za-z0-9._~/-]*)?$`)
)

func oneOf(allowed ...string) func(string) bool {
	return func(v string) bool { return slices.Contains(allowed, v) }
}

func matches(re *regexp.Regexp) func(string) bool { return re.MatchString }

// allowedValues says, per key, which values the record may hold.
var allowedValues = map[string]func(string) bool{
	keyContext:        matches(contextRe),
	keyClusterCreated: oneOf(recordTrue, "false"),
	keyKindName:       matches(kindRe),
	keyNamespace:      oneOf(operatorNS, natsNS, ollamaNS, cnpgNS, crewNamespace),
	keyMoot:           oneOf(crewName),
	keyRelease:        oneOf("nats/"+natsNS, "cnpg/"+cnpgNS, "kubemoot-operator/"+operatorNS),
	keySecret:         oneOf(trustSecret),
	keyCRDGroup:       oneOf(crdGroup, cnpgCRDGroup),
	keyManifest:       oneOf(ollamaManifest),
	keyFingerprintUID: matches(uidRe),
	keyFingerprintSrv: matches(serverRe),
	keyVersion:        func(v string) bool { return finalRe.MatchString(v) || rcRe.MatchString(v) },
	keyOptIn:          oneOf(optSource, optUnsigned, optInsecure, optManifestsDir),
	keyAnswerServer:   oneOf("host", flagCPU),
	keyAnswerEndpoint: matches(serverRe),
	keyAnswerModel:    func(v string) bool { return validModelName(v) },
	keyFinished:       func(v string) bool { _, err := time.Parse(time.RFC3339, v); return err == nil },
	keyModelServer:    oneOf(serverOllamaHost, serverVLLMHost, serverOllamaLocal),
	keyModel:          matches(objectRe),
	keyModelFile:      matches(fileRe),
	keyModelReplaced:  matches(modelRe),
	keyModelCopy:      matches(modelRe),
	keyModelCopyHost:  matches(serverRe),
}

// ErrRecordUntrusted is returned for a record that holds a key or value the install never writes.
var ErrRecordUntrusted = errors.New("the record is not trusted")

// Record is one install's state file.
type Record struct {
	Path  string
	lines []string
}

// RecordPath is the file for a context under dir; the name keeps only characters safe in a file name.
func RecordPath(dir, contextName string) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, contextName)
	return filepath.Join(dir, safe+".state")
}

// LoadRecord reads and validates the record at path. A missing file is an empty record.
func LoadRecord(path string) (*Record, error) {
	rec := &Record{Path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return rec, nil
	}
	if err != nil {
		return nil, err
	}
	for i, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		if err := validLine(line); err != nil {
			return nil, fmt.Errorf("%w: %s line %d (%q)", ErrRecordUntrusted, path, i+1, line)
		}
		rec.lines = append(rec.lines, line)
	}
	return rec, rec.checkKind()
}

func validLine(line string) error {
	key, value, ok := strings.Cut(line, "=")
	check := allowedValues[key]
	if !ok || check == nil || !check(value) {
		return ErrRecordUntrusted
	}
	return nil
}

// checkKind rejects a record whose kind cluster does not agree with its context.
func (r *Record) checkKind() error {
	kind := r.Get(keyKindName)
	if kind == "" && r.Get(keyClusterCreated) == recordTrue {
		return fmt.Errorf("%w: %s (it says a kind cluster was created but names none)", ErrRecordUntrusted, r.Path)
	}
	if kind != "" && r.Get(keyContext) != "kind-"+kind {
		return fmt.Errorf("%w: %s (kind cluster %s does not match context %s)", ErrRecordUntrusted, r.Path, kind, r.Get(keyContext))
	}
	return nil
}

// Exists reports whether anything is recorded.
func (r *Record) Exists() bool { return len(r.lines) > 0 }

// All is every value recorded under key, in order.
func (r *Record) All(key string) []string {
	var out []string
	for _, line := range r.lines {
		if k, v, _ := strings.Cut(line, "="); k == key {
			out = append(out, v)
		}
	}
	return out
}

// Get is the first value under key, or "".
func (r *Record) Get(key string) string {
	if all := r.All(key); len(all) > 0 {
		return all[0]
	}
	return ""
}

// Has reports whether key=value is recorded.
func (r *Record) Has(key, value string) bool { return slices.Contains(r.All(key), value) }

// Add records one more value, once, and writes it to disk before returning, so an install that
// stops half way can still be removed.
func (r *Record) Add(key, value string) error {
	line := key + "=" + value
	if err := validLine(line); err != nil {
		return fmt.Errorf("refusing to record %q: %w", line, err)
	}
	if slices.Contains(r.lines, line) {
		return nil
	}
	if r.Path == "" { // an in-memory record, built from labelled objects, never written
		r.lines = append(r.lines, line)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(r.Path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(r.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		_ = f.Close()
		return err
	}
	r.lines = append(r.lines, line)
	return f.Close()
}

// SetOnce records a single-valued key; the first writer wins, so a rerun cannot turn "kmctl created
// this cluster" into "the user did".
func (r *Record) SetOnce(key, value string) error {
	if r.Get(key) != "" {
		return nil
	}
	return r.Add(key, value)
}

// Forget deletes the record file.
func (r *Record) Forget() error {
	r.lines = nil
	if r.Path == "" {
		return nil
	}
	if err := os.Remove(r.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// FindRecords lists the validated records in dir.
func FindRecords(dir string) ([]*Record, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.state"))
	if err != nil {
		return nil, err
	}
	var out []*Record
	for _, p := range paths {
		rec, err := LoadRecord(p)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, nil
}
