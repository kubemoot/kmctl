package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/kubemoot/kmoot/internal/client"
)

// The keys of an agent's policy ConfigMap that the operator writes from the prompt layers. The names are
// the operator's: they come from operator/internal/promptlayers in the kubemoot repository (SystemKey,
// LayersKey and the reserved model-binding.json), and a change there is a change here.
const (
	policySuffix    = "-policy"
	policySystemKey = "system.txt"
	policyLayersKey = "layers.json"
	// policyBindingKey is the model binding the operator writes beside the prompts; it is not a prompt.
	policyBindingKey = "model-binding.json"
)

// promptSource says where one file of an agent's effective prompt came from: an entry of layers.json.
type promptSource struct {
	Layer  string `json:"layer"`
	Module string `json:"module"`
	Use    string `json:"use"`
	// Role is the discussRole a crew-archetype file was written for; the operator writes it only for those.
	Role string `json:"role,omitempty"`
}

// promptShowOptions are the flags of `prompt show`.
type promptShowOptions struct {
	file   string
	layers bool
}

func newPromptShowCommand(f *client.Factory) *cobra.Command {
	var opts promptShowOptions
	cmd := &cobra.Command{
		Use:   "show AGENT",
		Short: "Print the effective prompt of an agent, with the layer each file came from",
		Long: "Print what an agent reads: the files the operator wrote to its policy ConfigMap from the prompt layers\n" +
			"(base, moot-archetype, moot, crew-archetype, crew, agent). system.txt is the system prompt; the other files are the turn, tool and\n" +
			"schema files the runtime reads by name. layers.json says which layer and PromptModule gave each file.\n" +
			"Each file is printed under a marker line that names its layer and module.",
		Example: "  kubectl kmoot prompt show pilot-coordinator\n" +
			"  kubectl kmoot prompt show pilot-coordinator -n pilot --layers\n" +
			"  kubectl kmoot prompt show pilot-coordinator --file ratify.md",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cs, err := f.Clientset()
			if err != nil {
				return fmt.Errorf("build client: %w", err)
			}
			return showPrompt(cmd.Context(), cs, f.Namespace(), args[0], opts, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&opts.file, "file", "", "print only this file of the effective prompt, as the runtime reads it (system.txt, ratify.md, ...)")
	cmd.Flags().BoolVar(&opts.layers, "layers", false, "print which layer and module gave each file, and not the text")
	return cmd
}

// showPrompt reads the policy ConfigMap of an agent and writes what the options ask for.
func showPrompt(ctx context.Context, cs kubernetes.Interface, namespace, agent string, opts promptShowOptions, w io.Writer) error {
	cmName := agent + policySuffix
	cm, err := cs.CoreV1().ConfigMaps(namespace).Get(ctx, cmName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return fmt.Errorf("no policy ConfigMap %q in namespace %q: the operator writes it when the Agent %q reconciles (find the agent with: kubectl kmoot agent list -n %s)",
			cmName, namespace, agent, namespace)
	}
	if err != nil {
		return fmt.Errorf("read the policy ConfigMap %q: %w", cmName, err)
	}
	return renderPrompt(cm.Data, opts, w)
}

// renderPrompt writes the files of a policy ConfigMap's data as the options ask for.
func renderPrompt(data map[string]string, opts promptShowOptions, w io.Writer) error {
	sources, err := readSources(data)
	if err != nil {
		return err
	}
	names := promptFileNames(data)
	if opts.file != "" {
		if _, ok := data[opts.file]; !ok || opts.file == policyLayersKey || opts.file == policyBindingKey {
			return fmt.Errorf("the agent has no prompt file %q; it has: %s", opts.file, strings.Join(names, ", "))
		}
		names = []string{opts.file}
	}
	if opts.layers {
		return writeLayers(w, names, sources)
	}
	if opts.file != "" {
		_, err := fmt.Fprintln(w, strings.TrimRight(data[opts.file], "\n"))
		return err
	}
	return writeFiles(w, names, data, sources)
}

// readSources reads layers.json. A policy written before layers existed has none, and every file reads as the crew layer.
func readSources(data map[string]string) (map[string]promptSource, error) {
	sources := map[string]promptSource{}
	raw, ok := data[policyLayersKey]
	if !ok || raw == "" {
		return sources, nil
	}
	if err := json.Unmarshal([]byte(raw), &sources); err != nil {
		return nil, fmt.Errorf("%s is not valid: %w", policyLayersKey, err)
	}
	return sources, nil
}

// promptFileNames lists the prompt files of the data: system.txt first, then the others by name.
func promptFileNames(data map[string]string) []string {
	var names []string
	for k := range data {
		if k != policySystemKey && k != policyLayersKey && k != policyBindingKey {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	if _, ok := data[policySystemKey]; ok {
		names = append([]string{policySystemKey}, names...)
	}
	return names
}

func writeLayers(w io.Writer, names []string, sources map[string]promptSource) error {
	if _, err := fmt.Fprintf(w, "%-40s %-7s %-15s %-12s %s\n", "FILE", "USE", "LAYER", "ROLE", "MODULE"); err != nil {
		return err
	}
	for _, name := range names {
		s := sources[name]
		if name == policySystemKey {
			s = promptSource{Layer: "merged", Module: "the system files, joined by layer", Use: "system"}
		}
		if _, err := fmt.Fprintf(w, "%-40s %-7s %-15s %-12s %s\n", name, orDash(s.Use), orDash(s.Layer), orDash(s.Role), orDash(s.Module)); err != nil {
			return err
		}
	}
	return nil
}

func writeFiles(w io.Writer, names []string, data map[string]string, sources map[string]promptSource) error {
	for i, name := range names {
		if i > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "# --- %s%s ---\n%s\n", name, markerSuffix(name, sources), strings.TrimRight(data[name], "\n")); err != nil {
			return err
		}
	}
	return nil
}

// markerSuffix is the " [layer: module]" a file's marker line ends with.
func markerSuffix(name string, sources map[string]promptSource) string {
	if name == policySystemKey {
		return " [merged system files]"
	}
	s, ok := sources[name]
	if !ok {
		return ""
	}
	if s.Role != "" {
		return fmt.Sprintf(" [%s (%s): %s]", orDash(s.Layer), s.Role, orDash(s.Module))
	}
	return fmt.Sprintf(" [%s: %s]", orDash(s.Layer), orDash(s.Module))
}
