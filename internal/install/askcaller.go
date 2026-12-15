package install

import (
	"context"
	"errors"
	"strings"

	"github.com/kubemoot/kmoot/internal/clierr"
)

// productionAskNote is what the next steps say about asking in production: the door refuses an anonymous caller.
const productionAskNote = "In production mode the door needs an identified caller: your kubeconfig's bearer token, a ServiceAccount you may mint a token for " +
	"(add --token-service-account NAMESPACE/NAME), or a saved sign-in (kubectl kmoot login)."

// askAsCaller asks the first question the way kubectl kmoot conversation ask does, as an identified caller (a
// port-forward with the caller's bearer token), because production mode's Moot refuses an anonymous one.
func (r *run) askAsCaller(ctx context.Context) error {
	name, args := r.in.D.askBinary()
	args = append(args, "--context", r.target.Context, "conversation", "ask", crewName, r.in.O.Ask, "-n", crewNamespace,
		"-o", "quiet", "--timeout", r.in.O.askTimeout().String())
	out, err := r.in.D.Run.Run(ctx, "", name, args...)
	if err != nil {
		return errors.Join(noIdentityError(r.in.D.Self(), r.target.Context, r.in.D.GOOS), err)
	}
	r.answer = strings.TrimSpace(out)
	if r.answer == "" {
		return errors.New("no synthesis received: the crew did not answer")
	}
	return nil
}

// noIdentityError says how to ask as an identified caller, for a production install whose --ask could not.
func noIdentityError(self, contextName, goos string) error {
	question := quoteQuestion("What can you do?", goos)
	return clierr.New("in production mode the crew's door refuses an anonymous caller, and the question could not be asked as an identified one",
		"Ask as an identified caller yourself: with a kubeconfig that has a bearer token run "+self+" --context "+contextName+" conversation ask "+crewName+" "+question+" -n "+crewNamespace+
			"; with a client-certificate kubeconfig add --token-service-account NAMESPACE/NAME (a ServiceAccount you may create tokens for), or run "+self+" login first.", nil)
}

func (d *Deps) askBinary() (string, []string) {
	if d.AskBinary != nil {
		return d.AskBinary()
	}
	return toolKubectl, []string{"kmoot"}
}
