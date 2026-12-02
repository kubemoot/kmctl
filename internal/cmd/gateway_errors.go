package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"syscall"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kmctl/internal/conversation"
	"github.com/kubemoot/kmctl/internal/door"
	"github.com/kubemoot/kmctl/internal/resource"
	"github.com/kubemoot/kmctl/internal/svcforward"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
)

// explainGateway explains a failed call to a crew's discussion gateway. A 401 or
// 403 is the gateway refusing the caller (the crew verifies who is asking); a 404
// that says the conversation was not found is explained as that; any other 404 or
// 503 first checks that the crew exists in the namespace, and names the namespaces
// where it does when it does not. Errors that are not an HTTP status (an
// unreachable cluster) are returned unchanged.
func explainGateway(ctx context.Context, f *client.Factory, err error, crew, namespace string) error {
	return explainGatewayFor(ctx, f, err, crew, namespace, readAction)
}

// explainGatewayFor is explainGateway for a caller who acts on a conversation: the refusals
// name the action and the role that allows it to an operator.
func explainGatewayFor(ctx context.Context, f *client.Factory, err error, crew, namespace string, act gatewayAction) error {
	var se *apierrors.StatusError
	if !errors.As(err, &se) {
		return err
	}
	ref := doorFor(ctx, f, crew, namespace)
	if refusal := gatewayRefusal(f, se, ref, act); refusal != nil {
		return refusal
	}
	code := int(se.Status().Code)
	if code == http.StatusNotFound || code == http.StatusServiceUnavailable {
		if e := crewElsewhere(ctx, f, crew, namespace); e != nil {
			e.Cause = err
			return e
		}
	}
	return gatewayStatus(code, ref, ref.service, err)
}

// doorRef names the door a call went to, so an error speaks of what the person addressed: the
// Moot door of the namespace, or, in a namespace with no Moot, the crew's own gateway.
type doorRef struct {
	crew, namespace string
	moot            bool
	// service is the Service that serves the crew, for a hint about where to look.
	service string
}

// doorFor names the door that serves the crew, from one read of the Moot. A Moot that cannot be
// read names the crew's own gateway.
func doorFor(ctx context.Context, f *client.Factory, crew, namespace string) doorRef {
	ref := doorRef{crew: crew, namespace: namespace, service: door.CrewService(crew)}
	moot, err := lookupMoot(ctx, f, crew, namespace)
	if err != nil || moot == nil {
		return ref
	}
	ref.moot, ref.service = true, door.MootService
	if target, err := door.For(moot, crew, namespace); err == nil {
		ref.service = target.Service
	}
	return ref
}

// name is the door as a noun phrase.
func (d doorRef) name() string {
	if d.moot {
		return fmt.Sprintf("the Moot door of namespace %q", d.namespace)
	}
	return fmt.Sprintf("the discussion gateway of crew %q", d.crew)
}

// where says where the door is, when its name does not already.
func (d doorRef) where() string {
	if d.moot {
		return ""
	}
	return fmt.Sprintf(" in namespace %q", d.namespace)
}

// conversationNotFound is the gateway's one answer for a conversation that does not
// exist and one the caller may not see, so an id cannot be probed.
const conversationNotFound = "conversation not found"

// statusText is what the gateway said: the body of a reply that is not a Status.
func statusText(se *apierrors.StatusError) string {
	st := se.Status()
	if st.Details != nil {
		for _, c := range st.Details.Causes {
			if c.Message != "" {
				return c.Message
			}
		}
	}
	return st.Message
}

// gatewayUnauthorized explains a 401 from the gateway by what kmctl sent.
func gatewayUnauthorized(f *client.Factory, d doorRef, err error) *clierr.Error {
	crew, namespace := d.crew, d.namespace
	switch {
	case f.Caller.Bearer != "":
		return clierr.New(d.name()+" did not accept your sign-in",
			"Your saved sign-in may be for another issuer or audience, or the crew changed its oidc settings. Sign in again with: "+loginCommand(crew, namespace), err)
	case f.Caller.ServiceAccount != "":
		return clierr.New(fmt.Sprintf("%s did not accept the token minted for service account %s", d.name(), f.Caller.ServiceAccount),
			"The Moot's spec.door.access.tokenAudiences may need --token-audience, and the account needs get on the Crew: kubectl auth can-i get crews.kubemoot.ai/"+crew+" -n "+namespace+" --as system:serviceaccount:"+strings.ReplaceAll(f.Caller.ServiceAccount, "/", ":"), err)
	case f.SendsToken():
		return clierr.New(d.name()+" did not accept your Kubernetes token",
			"The namespace's door verifies who is asking (the Moot's spec.door.access). A token that has expired or has the wrong audience is refused; a kubeconfig token cannot carry an audience, so for a crew with tokenAudiences use --token-service-account NAMESPACE/NAME with --token-audience", err)
	}
	return clierr.New(fmt.Sprintf("the crew %q requires a Kubernetes token (HTTP 401), and your kubeconfig has none (it signs in with a client certificate)", crew),
		"Get one by naming a ServiceAccount you may create tokens for: --token-service-account NAMESPACE/NAME (needs create on serviceaccounts/token), "+
			"or sign in with a kubeconfig user that has a token or an OIDC login. Add --token-audience when the crew sets tokenAudiences", err)
}

// gatewayForbidden explains a 403: the caller is known and may not use the crew.
func gatewayForbidden(d doorRef, err error) *clierr.Error {
	return clierr.New(d.name()+" refused your identity",
		"Using a crew needs get on the Crew; check yours with: kubectl auth can-i get crews.kubemoot.ai/"+d.crew+" -n "+d.namespace, err)
}

// gatewayAction is what a caller does to a conversation, which decides what an
// operator needs to do it: the permission on crews/conversations and the ClusterRole
// that grants it.
type gatewayAction struct {
	verb string // read, stop, pause, resume, delete
	perm string // get, update, delete
	role string
	// force is set when a delete was told to stop a running discussion first.
	force bool
}

var readAction = gatewayAction{verb: "read", perm: "get", role: "kubemoot-conversation-reader"}

// controlAction is the action of a stop, pause, resume or delete.
func controlAction(verb string) gatewayAction {
	perm := "update"
	if verb == "delete" {
		perm = "delete"
	}
	return gatewayAction{verb: verb, perm: perm, role: "kubemoot-conversation-controller"}
}

// conversationRefused explains the door's 404 for a conversation. The door answers it the same
// whether the conversation does not exist, has expired, or belongs to another caller, so an id
// cannot be probed; kmctl says no more than that.
func conversationRefused(crew string, act gatewayAction, err error) *clierr.Error {
	return clierr.New(fmt.Sprintf("no conversation with that id that you may see on crew %q", crew),
		fmt.Sprintf(`It does not exist, has expired, or belongs to another caller. An operator with %s on crews/conversations (the ClusterRole %s) can %s it with --reason "<why>"`,
			act.perm, act.role, act.verb), err)
}

// gatewayRefusal explains the gateway refusing the caller or the request: 401, 403, a
// conversation that is not the caller's, or a missing reason. It is nil for any other answer.
func gatewayRefusal(f *client.Factory, se *apierrors.StatusError, d doorRef, act gatewayAction) *clierr.Error {
	text := statusText(se)
	switch code := int(se.Status().Code); {
	case code == http.StatusUnauthorized:
		return gatewayUnauthorized(f, d, se)
	case code == http.StatusForbidden:
		return gatewayForbidden(d, se)
	case code == http.StatusNotFound && strings.Contains(text, conversationNotFound):
		return conversationRefused(d.crew, act, se)
	case code == http.StatusBadRequest && strings.Contains(text, client.HeaderAccessReason):
		return clierr.New(fmt.Sprintf("%s wants a reason to %s another caller's conversation", d.name(), act.verb),
			`Say why with --reason "<text>" (1 to 200 characters); the gateway audits it`, se)
	}
	return nil
}

// openGateway opens a client to the discussion gateway that serves the crew through a
// port-forward to one of its pods, as kubectl port-forward does, as the caller (it
// sends the caller's Kubernetes token); the caller closes it with the returned function.
// A namespace with a Moot is reached at the Moot's door, at the address its status reports,
// and the crew is named in each call; a namespace with no Moot keeps a gateway for each crew.
// A failure is explained: the Moot cannot be read, the Service or crew is missing, the forward
// is not allowed, or no pod is ready.
func openGateway(ctx context.Context, f *client.Factory, crew, namespace string) (rest.Interface, func(), error) {
	moot, err := lookupMoot(ctx, f, crew, namespace)
	if err != nil {
		return nil, nil, err
	}
	target, err := door.For(moot, crew, namespace)
	if err != nil {
		return nil, nil, clierr.New(err.Error(), "Check the door with: kubectl get moot moot -n "+namespace, err)
	}
	if err := chooseIdentity(ctx, f, crew, namespace, moot); err != nil {
		return nil, nil, err
	}
	rc, stop, err := f.GatewayClient(ctx, namespace, target.Service, target.Port)
	if err != nil {
		return nil, nil, explainGatewayOpen(ctx, f, err, crew, namespace, target)
	}
	return rc, stop, nil
}

// doorService is the Service that serves the crew, for a hint about where to look.
func doorService(ctx context.Context, f *client.Factory, crew, namespace string) string {
	return doorFor(ctx, f, crew, namespace).service
}

// explainGatewayOpen explains why the port-forward to the gateway could not open.
func explainGatewayOpen(ctx context.Context, f *client.Factory, err error, crew, namespace string, target door.Target) error {
	var caller *client.CallerError
	if errors.As(err, &caller) {
		return explainCaller(f, caller)
	}
	switch {
	case apierrors.IsForbidden(err):
		return clierr.New(fmt.Sprintf("you are not allowed to reach the discussion gateway of crew %q in namespace %q", crew, namespace),
			"kmctl port-forwards to it, which takes get on services, list on pods, and create on pods/portforward; check yours with: kubectl auth can-i create pods/portforward -n "+namespace, err)
	case apierrors.IsNotFound(err):
		return explainGateway(ctx, f, err, crew, namespace)
	case errors.Is(err, svcforward.ErrNoReadyPod):
		return gatewayStatus(http.StatusServiceUnavailable, doorRef{crew, namespace, target.Moot, target.Service}, target.Service, err)
	case errors.Is(err, svcforward.ErrNoPodsSelected):
		return clierr.New(fmt.Sprintf("the discussion gateway service of crew %q in namespace %q selects no pods", crew, namespace),
			"A Service without a selector has nothing to forward to; check how "+noSelectorWhere(target), err)
	}
	return clierr.New(fmt.Sprintf("could not reach the discussion gateway of crew %q in namespace %q", crew, namespace),
		"kmctl port-forwards to it, as kubectl port-forward does; check that you can with: kubectl port-forward -n "+namespace+" svc/"+target.Service+" 8080:"+target.Port, err)
}

// noSelectorWhere says who defines the gateway Service that selects no pods: the operator for a
// Moot's door, the crew's chart for a crew's own gateway.
func noSelectorWhere(target door.Target) string {
	if target.Moot {
		return "the operator defines the Moot's door " + target.Service
	}
	return "the crew's chart defines " + target.Service
}

// explainCaller explains why kmctl could not be the caller asked for: the account it
// may not mint a token for, or a flag that is not valid.
func explainCaller(f *client.Factory, err *client.CallerError) error {
	if apierrors.IsForbidden(err.Err) {
		return clierr.New(fmt.Sprintf("you are not allowed to mint a token for service account %s", f.Caller.ServiceAccount),
			"Minting takes create on serviceaccounts/token for that account; check yours with: kubectl auth can-i create serviceaccounts/token -n "+strings.SplitN(f.Caller.ServiceAccount, "/", 2)[0], err)
	}
	return err
}

// gatewayStatus explains the gateway's HTTP status once the crew is known to be
// in the namespace (or cannot be looked up).
func gatewayStatus(code int, d doorRef, service string, err error) *clierr.Error {
	check := fmt.Sprintf("Check the crew with: kmctl crew get %s -n %s", d.crew, d.namespace)
	namespace := d.namespace
	switch code {
	case http.StatusNotFound:
		return clierr.New(d.name()+" was not found"+d.where(), check, err)
	case http.StatusServiceUnavailable:
		return clierr.New(d.name()+d.where()+" is not ready",
			"Its pods may still be starting. "+check, err)
	}
	return clierr.New(fmt.Sprintf("%s answered HTTP %d", d.name(), code),
		fmt.Sprintf("See its logs with: kubectl logs -n %s svc/%s", namespace, service), err)
}

// crewElsewhere returns an explanation when no crew of that name is in the
// namespace, or nil when it is there or the lookup cannot tell.
func crewElsewhere(ctx context.Context, f *client.Factory, crew, namespace string) *clierr.Error {
	dc, err := f.Dynamic()
	if err != nil {
		return nil
	}
	if _, err := resource.Get(ctx, dc, resource.Crew, namespace, crew); !clierr.MissingObject(err) {
		return nil
	}
	found, err := namespacesWithCrew(ctx, dc, crew)
	return crewNotFound(crew, namespace, found, err)
}

// namespacesWithCrew lists the namespaces that hold a crew of that name.
func namespacesWithCrew(ctx context.Context, dc dynamic.Interface, crew string) ([]string, error) {
	list, err := resource.List(ctx, dc, resource.Crew, "", true)
	if err != nil {
		return nil, err
	}
	var found []string
	for i := range list.Items {
		if list.Items[i].GetName() == crew {
			found = append(found, list.Items[i].GetNamespace())
		}
	}
	slices.Sort(found)
	return found, nil
}

// crewNotFound says the crew is not in the namespace and where to find it:
// the namespaces that hold it, or, when kmctl may not list crews across the
// cluster (listErr), how to look.
func crewNotFound(crew, namespace string, found []string, listErr error) *clierr.Error {
	noun := kindNouns[resource.Crew.Plural]
	msg := noun.notIn(crew, namespace)
	switch {
	case listErr != nil:
		return clierr.New(msg, "Pass its namespace with -n. "+noun.findHint(), nil)
	case len(found) == 0:
		return clierr.New(msg+"; no namespace has a crew of that name", noun.findHint(), nil)
	case len(found) == 1:
		return clierr.New(fmt.Sprintf("%s; found in %q", msg, found[0]), "Pass -n "+found[0], nil)
	}
	return clierr.New(fmt.Sprintf("%s; found in %s", msg, quoteAll(found)), "Pass -n with one of those namespaces", nil)
}

func quoteAll(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = fmt.Sprintf("%q", v)
	}
	return strings.Join(quoted, ", ")
}

// streamCut explains a discussion stream that ended with an error before the
// crew answered. A closed stdout (a pipe whose reader left) is not the stream's
// fault and is returned unchanged.
func streamCut(err error, o conversation.Options) error {
	if errors.Is(err, syscall.EPIPE) {
		return err
	}
	return clierr.New("the discussion stream closed before the crew answered; the discussion may still finish",
		"Reattach: "+conversation.Reattach(o.Crew, o.Namespace, o.ConversationID), err)
}
