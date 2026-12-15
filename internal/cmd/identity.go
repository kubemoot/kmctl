package cmd

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/clierr"
	"github.com/kubemoot/kmoot/internal/door"
	"github.com/kubemoot/kmoot/internal/oidcauth"
	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// newTokenCache opens the place sign-ins are kept; tests replace it.
var newTokenCache = oidcauth.DefaultCache

// openBrowser opens a URL in the person's browser; tests replace it.
var openBrowser = launchBrowser

func launchBrowser(url string) error {
	name, args, err := browserCommand(runtime.GOOS, url)
	if err != nil {
		return err
	}
	c := exec.Command(name, args...)
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}

// browserCommand is the command that opens a web address on that operating system. It refuses
// anything that is not an http or https address, which the system would otherwise run as a file
// or a protocol handler.
func browserCommand(goos, url string) (string, []string, error) {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return "", nil, errors.New("not a web address")
	}
	switch goos {
	case "darwin":
		return "open", []string{url}, nil
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", url}, nil
	}
	return "xdg-open", []string{url}, nil
}

// registerOIDCFlags adds the flags that replace the issuer and client the namespace's Moot names.
func registerOIDCFlags(cmd *cobra.Command, f *client.Factory) {
	pf := cmd.Flags()
	if cmd.Name() == "conversation" {
		pf = cmd.PersistentFlags()
	}
	pf.StringVar(&f.Caller.OIDCIssuer, "oidc-issuer", "",
		"OpenID Connect issuer URL, instead of the one in the namespace Moot's spec.door.access.oidc")
	pf.StringVar(&f.Caller.OIDCClientID, "oidc-client-id", oidcauth.DefaultClientID,
		"kmoot's client id at the issuer (a public client with no secret)")
}

// lookupMoot finds the namespace's Moot (the one whose status.namespace is the namespace), which every namespace with a crew has. A Moot that does not
// exist yet (the operator is still creating it) is an error that says so, and nothing is sent. A
// Moot that cannot be read is an error that says what to check: kmoot cannot tell which door serves
// the crew without it.
func lookupMoot(ctx context.Context, f *client.Factory, namespace string) (*unstructured.Unstructured, error) {
	moot, err := door.Lookup(ctx, f.Moots, namespace)
	var callerErr *client.CallerError
	switch {
	case errors.As(err, &callerErr):
		return nil, err
	case errors.Is(err, door.ErrMootBeingCreated):
		return nil, mootBeingCreated(namespace, err)
	case err != nil:
		return nil, mootUnreadable(namespace, err)
	}
	return moot, nil
}

// mootBeingCreated explains a namespace whose Moot is not there yet.
func mootBeingCreated(namespace string, err error) error {
	return clierr.New(fmt.Sprintf("the Moot of namespace %q is being created, so nothing was sent", namespace),
		"The operator creates the namespace's Moot when a crew appears and none is declared. Check the Moots you may see with: kubectl kmoot moot list; then try again", err)
}

func mootUnreadable(namespace string, err error) error {
	return clierr.New(fmt.Sprintf("could not read the Moot of namespace %q, which says where its door is and who may ask", namespace),
		"The operator lists the Moots whose namespace you may view, so it takes get on crews in that namespace; check yours with: kubectl auth can-i get crews.kubemoot.ai -n "+namespace, err)
}

// mootAccess reads what the namespace's Moot says about who may ask.
func mootAccess(moot *unstructured.Unstructured, f *client.Factory) oidcauth.Access {
	return oidcauth.AccessFromMoot(moot, oidcauth.Overrides{IssuerURL: f.Caller.OIDCIssuer, ClientID: f.Caller.OIDCClientID})
}

// chooseIdentity decides who kmoot is at the namespace's door, once, before the gateway is
// opened. moot is the namespace's Moot. In order of preference:
//
//  1. --token-service-account: a token minted for that ServiceAccount (tokenReview doors).
//  2. The person's saved OIDC sign-in, when the Moot has an oidc block or --oidc-issuer
//     is given. It is never started from here: with none saved, a door that takes the
//     kubeconfig's token too (tokenReview) and a kubeconfig that has one keep that token;
//     otherwise the person is told to run kubectl kmoot login.
//  3. The kubeconfig's bearer token.
//
// The OIDC token goes to the door only; Kubernetes never sees it.
func chooseIdentity(ctx context.Context, f *client.Factory, crew, namespace string, moot *unstructured.Unstructured) error {
	if f.Caller.ServiceAccount != "" {
		return nil
	}
	access := mootAccess(moot, f)
	if access.Issuer == nil {
		return nil
	}
	token, err := savedIDToken(ctx, access.Issuer)
	switch {
	case err == nil:
		f.Caller.Bearer = token
		return nil
	case access.TokenReview && f.KubeconfigHasToken() && errors.Is(err, oidcauth.ErrNotSignedIn):
		return nil
	case errors.Is(err, oidcauth.ErrNotSignedIn):
		return notSignedIn(crew, namespace, access.Issuer)
	}
	return clierr.New(fmt.Sprintf("could not use your saved sign-in for crew %q", crew),
		"Sign in again with: "+loginCommand(crew, namespace), err)
}

// savedIDToken is the saved sign-in's ID token. A place to keep sign-ins that cannot be found
// (no config directory) is the same as none saved.
func savedIDToken(ctx context.Context, iss *oidcauth.Issuer) (string, error) {
	cache, err := newTokenCache()
	if err != nil {
		return "", fmt.Errorf("%w: %v", oidcauth.ErrNotSignedIn, err)
	}
	return (&oidcauth.Source{Cache: cache}).IDToken(ctx, iss)
}

func loginCommand(crew, namespace string) string {
	return fmt.Sprintf("kubectl kmoot login --crew %s -n %s", crew, namespace)
}

func notSignedIn(crew, namespace string, iss *oidcauth.Issuer) error {
	return clierr.New(fmt.Sprintf("crew %q verifies who is asking through %s, and you are not signed in", crew, iss.URL),
		"Run: "+loginCommand(crew, namespace), nil)
}

func newLoginCommand(f *client.Factory) *cobra.Command {
	var crew string
	var device, noBrowser bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to the identity provider of a namespace's door",
		Long: `Sign in through the OpenID Connect issuer a namespace's door verifies, so kmoot can
ask its crews as you.

kubectl kmoot reads the issuer, the audience and the CA bundle from the namespace Moot's
spec.door.access.oidc through your kubeconfig (--crew names a crew of the namespace given with
-n, and -n says whose Moot it is: the Moot, not the crew, says who may ask), opens your browser to sign in
(authorization code with PKCE, redirected to a port on 127.0.0.1 only) and prints
the address too, for a shell without a browser. --device uses the device flow
instead, when the issuer offers it, for a machine that has no browser at all.

The ID token is kept in your user config directory under kmoot/tokens (the
directory is readable by you only, as are its files) and refreshed when it
expires. It goes to the namespace's door only: Kubernetes never sees it, and kmoot never
prints it. "kubectl kmoot logout" removes it.

Your identity provider needs a public client for kmoot (id "kmoot" unless you
pass --oidc-client-id) that allows redirects to http://127.0.0.1 on any port, and,
when the Moot's audience is another client, trust from that client to kmoot's so
the issuer will name the door as the token's audience.`,
		Example: `  kubectl kmoot login --crew demo -n crew-demo
  kubectl kmoot login --crew demo -n crew-demo --device
  kubectl kmoot login --oidc-issuer https://dex.example.org/dex --oidc-client-id kmoot`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLogin(cmd, f, crew, device, noBrowser)
		},
	}
	cmd.Flags().StringVar(&crew, flagCrew, "", "A crew of the namespace whose Moot's issuer to sign in to (the issuer is the Moot's, not the crew's)")
	cmd.Flags().BoolVar(&device, "device", false, "Use the device flow, for a machine without a browser")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "Print the address instead of opening a browser")
	registerOIDCFlags(cmd, f)
	return cmd
}

func runLogin(cmd *cobra.Command, f *client.Factory, crew string, device, noBrowser bool) error {
	if crew == "" && f.Caller.OIDCIssuer == "" {
		return clierr.New("name a crew of the namespace to sign in to, or the issuer",
			"Run: kubectl kmoot login --crew NAME -n NAMESPACE, or kubectl kmoot login --oidc-issuer URL", nil)
	}
	iss, err := loginIssuer(cmd.Context(), f, crew)
	if err != nil {
		return err
	}
	cache, err := newTokenCache()
	if err != nil {
		return err
	}
	l := &oidcauth.Login{Out: cmd.ErrOrStderr(), Device: device, Cache: cache}
	if !noBrowser {
		l.Open = openBrowser
	}
	res, err := l.Run(cmd.Context(), iss)
	if err != nil {
		return clierr.New(fmt.Sprintf("sign-in failed: %v", err), "Check the issuer, that kmoot's client is registered there, and try again", nil)
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Signed in as %s (token valid until %s, refreshed automatically).\n", who(res), res.Expiry.Local().Format("15:04 MST"))
	return nil
}

// loginIssuer is the issuer to sign in to: the namespace Moot's, or the one --oidc-issuer names.
func loginIssuer(ctx context.Context, f *client.Factory, crew string) (*oidcauth.Issuer, error) {
	ns := f.Namespace()
	moot, err := lookupMoot(ctx, f, ns)
	if access := mootAccess(moot, f); access.Issuer != nil {
		return access.Issuer, nil
	}
	if err != nil && f.Caller.OIDCIssuer == "" {
		return nil, err
	}
	return nil, clierr.New(fmt.Sprintf("the Moot of namespace %q does not verify OIDC sign-ins (spec.door.access.oidc is not set)", ns),
		"Check it with: kubectl kmoot moot list -o yaml; or give the issuer with --oidc-issuer (crew "+crew+" is asked through that door)", nil)
}

func who(r *oidcauth.Result) string {
	if r.Email != "" {
		return r.Email
	}
	return r.Subject
}

func newLogoutCommand(f *client.Factory) *cobra.Command {
	var crew string
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Forget the saved sign-in",
		Long: `Delete the ID and refresh tokens kmoot saved at login. With --crew (and -n) or
--oidc-issuer only that issuer's sign-in is deleted; with neither, every saved
sign-in is deleted. It does not sign you out of the identity provider.`,
		Example: `  kubectl kmoot logout --crew demo -n crew-demo
  kubectl kmoot logout`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLogout(cmd, f, crew)
		},
	}
	cmd.Flags().StringVar(&crew, flagCrew, "", "A crew of the namespace whose Moot's sign-in to delete")
	registerOIDCFlags(cmd, f)
	return cmd
}

func runLogout(cmd *cobra.Command, f *client.Factory, crew string) error {
	out := cmd.OutOrStdout()
	cache, err := newTokenCache()
	if err != nil {
		return err
	}
	if crew == "" && f.Caller.OIDCIssuer == "" {
		n, err := cache.DeleteAll()
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "Deleted %d saved sign-in(s).\n", n)
		return nil
	}
	moot, _ := lookupMoot(cmd.Context(), f, f.Namespace())
	access := mootAccess(moot, f)
	if access.Issuer == nil {
		return clierr.New(fmt.Sprintf("the Moot of namespace %q has no oidc block to find the sign-in of crew %q by", f.Namespace(), crew),
			"Give the issuer with --oidc-issuer, or run kubectl kmoot logout with no flags", nil)
	}
	had, err := cache.Delete(access.Issuer)
	if err != nil {
		return err
	}
	if had {
		_, _ = fmt.Fprintln(out, "Deleted the saved sign-in.")
	} else {
		_, _ = fmt.Fprintln(out, "There was no saved sign-in.")
	}
	return nil
}
