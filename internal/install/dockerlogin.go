package install

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kubemoot/kmctl/internal/selfcmd"
)

// Docker Desktop's nodes pull through its registry mirror, which uses the login of the Docker Engine, not the
// pull secret. So a private registry needs docker login on the machine. The password is never printed or put in
// an argument: the command decodes it from the --registry-auth file and pipes it to --password-stdin.

// dockerLoginCommand is the one-line command that logs Docker in to the source registry with the credentials of
// the --registry-auth file, for the shell of the OS (PowerShell on Windows, a POSIX shell with jq elsewhere).
func (o Options) dockerLoginCommand(goos string) string {
	host, file := registryHost(o.Source), o.RegistryAuth
	if goos == goosWindows {
		return "$a=(Get-Content -Raw " + selfcmd.Quote(file, goos) + " | ConvertFrom-Json).auths.'" + host + "'.auth; " +
			"$u,$p=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($a)) -split ':',2; " +
			"$p | docker login " + host + " -u $u --password-stdin"
	}
	return "jq -r '.auths[\"" + host + "\"].auth' " + selfcmd.Quote(file, goos) + " | base64 -d | " +
		"{ IFS=: read -r u p; printf %s \"$p\" | docker login " + host + " -u \"$u\" --password-stdin; }"
}

// loginCredentials are the user and password of the source host in the --registry-auth file.
func (in *Installer) loginCredentials() (user, password string, err error) {
	host := registryHost(in.O.Source)
	data, err := registryAuthJSON(in.D.ReadFile, in.O.RegistryAuth, host)
	if err != nil {
		return "", "", err
	}
	var cfg struct {
		Auths map[string]dockerAuth `json:"auths"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return "", "", err
	}
	entry := cfg.Auths[host]
	if entry.Username != "" && entry.Password != "" {
		return entry.Username, entry.Password, nil
	}
	raw, err := base64.StdEncoding.DecodeString(entry.Auth)
	user, password, ok := strings.Cut(string(raw), ":")
	if err != nil || !ok {
		return "", "", stop("the credentials for "+host+" in "+in.O.RegistryAuth+" cannot be used for docker login.", "Run docker login "+host+" yourself.")
	}
	return user, password, nil
}

// wantsDockerLogin is true when the install should offer docker login: Docker Desktop, credentials given.
func (in *Installer) wantsDockerLogin(t Target) bool {
	return in.O.RegistryAuth != "" && !in.O.DryRun && t.Context == contextDockerDesktop && in.D.Have(toolDocker)
}

// stepDockerLogin offers to log Docker in to the source registry, because Docker Desktop's nodes pull through its
// own mirror, which uses that login. The question defaults to yes; --yes answers it.
func (in *Installer) stepDockerLogin(ctx context.Context, f *flow) error {
	f.login, in.loggedIn = "", false
	if !in.wantsDockerLogin(f.target) {
		return nil
	}
	host := registryHost(in.O.Source)
	yes, err := in.UI.Confirm("dockerlogin", "--yes", "Log Docker in to "+host+" with the pull credentials? Docker Desktop's nodes pull through Docker's own login.",
		func() bool { return in.O.Yes }, true)
	if err != nil {
		return err
	}
	if !yes {
		f.login = "not done: run the command printed below if the images cannot be downloaded"
		return nil
	}
	user, password, err := in.loginCredentials()
	if err != nil {
		return err
	}
	if out, err := in.D.Run.Run(ctx, password, toolDocker, "login", host, "-u", user, "--password-stdin"); err != nil {
		return stop(fmt.Sprintf("docker login %s failed: %s", host, tail(strings.ReplaceAll(out+" "+err.Error(), password, "***"), 300)),
			"Run it yourself:\n  "+in.O.dockerLoginCommand(in.D.GOOS))
	}
	in.loggedIn = in.D.dockerLoggedInUser(ctx, host) != ""
	if !in.loggedIn {
		f.login = "docker login ran, but Docker holds no login for " + host + ": run the command printed below"
		return nil
	}
	f.login = "Docker is logged in to " + host
	return nil
}

// dockerLoggedInUser is the user Docker holds a login for at host, or "". It asks the credential helper the config
// names (on Docker Desktop for Windows, "desktop"), because an "auths" entry alone proves nothing: a logout can leave
// an empty one. With no helper, the entry's own auth value counts.
func (d *Deps) dockerLoggedInUser(ctx context.Context, host string) string {
	if d.DockerConfig == "" {
		return ""
	}
	data, err := d.ReadFile(d.DockerConfig)
	if err != nil {
		return ""
	}
	var cfg struct {
		CredsStore  string                `json:"credsStore"`
		CredHelpers map[string]string     `json:"credHelpers"`
		Auths       map[string]dockerAuth `json:"auths"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return ""
	}
	helper := cfg.CredHelpers[host]
	if helper == "" {
		helper = cfg.CredsStore
	}
	if helper == "" {
		return userOfAuth(cfg.Auths[host])
	}
	out, err := d.Run.Run(ctx, host, "docker-credential-"+helper, "get")
	if err != nil {
		return ""
	}
	var cred struct{ Username string }
	if json.Unmarshal([]byte(out), &cred) != nil {
		return ""
	}
	return cred.Username
}

// userOfAuth is the user in an "auths" entry that holds a login, or "".
func userOfAuth(a dockerAuth) string {
	if a.Username != "" && a.Password != "" {
		return a.Username
	}
	raw, err := base64.StdEncoding.DecodeString(a.Auth)
	if err != nil {
		return ""
	}
	user, pass, ok := strings.Cut(string(raw), ":")
	if !ok || pass == "" {
		return ""
	}
	return user
}
