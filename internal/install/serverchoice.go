package install

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"charm.land/huh/v2"
	"github.com/kubemoot/kmctl/internal/accel"
)

// otherServerLine is the menu option for a model server this machine did not find at a default address.
const otherServerLine = "A model server at another address"

const (
	answerRetry = "retry"
	answerMenu  = "menu"
)

// errBackToMenu says the person gave up on typing an address and wants the menu again.
var errBackToMenu = errors.New("back to the model server menu")

// askServer is the model-server menu, asked until a server is chosen: one found, the CPU model, the stop to
// install Ollama, or a server at an address the person types.
func (in *Installer) askServer(ctx context.Context, found []HostServer, cpuFits bool) (ModelChoice, error) {
	for {
		pick := in.recall(questionModelServer, in.defaultServerPick(found, cpuFits))
		_, note := serverMenuText(found)
		q := Question{
			ID: questionModelServer, Hint: "--model-server host|cpu, --model-endpoint URL", Note: note,
			Default:  cmp.Or(optionIndex(modelOptions(found, cpuFits), pick), 1),
			Answered: func() bool { return false },
			Field:    func() huh.Field { return modelSelect(found, cpuFits, &pick) },
		}
		if err := in.UI.Ask([]Question{q}); err != nil {
			return ModelChoice{}, err
		}
		switch pick {
		case choiceOther:
			srv, err := in.askAddress(ctx)
			if errors.Is(err, errBackToMenu) {
				continue
			}
			return ModelChoice{Host: &srv}, err
		case choiceOllama:
			return ModelChoice{}, stop("Nothing was changed. Install Ollama, then run kubectl kmoot install again.",
				"Download Ollama from https://ollama.com/download, start it, and run kubectl kmoot install again: it finds Ollama and uses your accelerator. Ollama on another machine is reached with the address option.")
		}
		in.remember(questionModelServer, pick)
		return in.modelFor(pick, found), nil
	}
}

// defaultServerPick is the first server found; with none, installing Ollama when an accelerator would go
// unused or the CPU model cannot fit, else the CPU model.
func (in *Installer) defaultServerPick(found []HostServer, cpuFits bool) string {
	switch {
	case len(found) > 0:
		return prefixHost + "0"
	case in.acc.Kind != accel.None || !cpuFits:
		return choiceOllama
	}
	return choiceCPU
}

// askAddress asks for the address of a model server and probes it as the default addresses are probed.
// A failure is shown, and the person may type another address or go back to the menu (errBackToMenu); a
// question that gets no answer (the input ended, Ctrl-C) ends the install, so it never asks without an end.
func (in *Installer) askAddress(ctx context.Context) (HostServer, error) {
	defer func(was bool) { in.UI.AllowBack = was }(in.UI.AllowBack)
	in.UI.AllowBack = true // the menu is always before it
	for {
		base, err := in.askAddressText()
		if errors.Is(err, ErrBack) {
			return HostServer{}, errBackToMenu
		}
		if err != nil {
			return HostServer{}, err
		}
		srv, problem := in.probeTyped(ctx, base)
		if problem == "" {
			in.UI.Decided("Model server", srv.Where(), "typed")
			return srv, nil
		}
		if again, err := in.askTryAgain(problem); err != nil || !again {
			return HostServer{}, cmpErr(err)
		}
	}
}

// cmpErr is err, or errBackToMenu when the person chose the menu.
func cmpErr(err error) error {
	if err != nil {
		return err
	}
	return errBackToMenu
}

// askAddressText asks for the address and returns it as the base URL to probe.
func (in *Installer) askAddressText() (string, error) {
	var typed string
	q := Question{
		ID: "model-address", Hint: "--model-endpoint URL",
		Answered: func() bool { return false },
		Field: func() huh.Field {
			return huh.NewInput().Title("Address of the model server, for example http://gaming-pc:11434 or 192.168.1.20:8000").
				Description("Any host name or IP address. A name with no port is taken as Ollama's, 11434.").Value(&typed).
				Validate(func(s string) error { _, err := ParseServerAddress(s); return err })
		},
	}
	if err := in.UI.Ask([]Question{q}); err != nil {
		return "", err
	}
	return ParseServerAddress(typed)
}

// probeTyped probes the address; problem is empty when a usable server answered, else says what is wrong.
func (in *Installer) probeTyped(ctx context.Context, base string) (srv HostServer, problem string) {
	srv, ok := in.D.probe(ctx, base)
	switch {
	case !ok:
		return HostServer{}, fmt.Sprintf("Nothing at %s answered as Ollama (/api/tags) or as an OpenAI-compatible server (/v1/models). "+
			"Check the address and port, that the server runs, and that it listens beyond its own loopback address (for Ollama, OLLAMA_HOST=0.0.0.0).", base)
	case len(srv.Models) == 0 && srv.Engine != EngineOllama:
		return HostServer{}, fmt.Sprintf("The server at %s answered but lists no models. Load one, or give another address.", base)
	}
	return srv, ""
}

// askTryAgain asks what to do after an address failed: type another, or go back to the menu.
func (in *Installer) askTryAgain(problem string) (bool, error) {
	pick, err := in.askTwo("model-address-retry", "--model-endpoint URL", "That address did not work.", problem,
		huh.NewOption("Type another address", answerRetry), huh.NewOption("Go back to the model server menu", answerMenu))
	if errors.Is(err, ErrBack) {
		return false, nil
	}
	return pick == answerRetry, err
}

// askTwo is a question with two answers and a note under the title; the first answer is the default. It returns the
// value of the one chosen.
func (in *Installer) askTwo(id, hint, title, note string, first, second huh.Option[string]) (string, error) {
	pick := first.Value
	q := Question{
		ID: id, Hint: hint, Note: note, Default: 1,
		Answered: func() bool { return false },
		Field: func() huh.Field {
			return huh.NewSelect[string]().Title(title).Description(note).Options(first, second).Value(&pick)
		},
	}
	err := in.UI.Ask([]Question{q})
	return pick, err
}
