package cmd

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kmctl/internal/install"
)

func TestUseASCIIByOSConsoleAndEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name    string
		goos    string
		console bool
		env     map[string]string
		want    bool
	}{
		{"windows console", "windows", true, nil, false},
		{"windows console with a locale variable", "windows", true, map[string]string{"LANG": "C"}, false},
		{"windows piped, no locale", "windows", false, nil, false},
		{"windows console, dumb", "windows", true, map[string]string{"TERM": "dumb"}, true},
		{"linux utf-8", "linux", true, map[string]string{"LANG": "en_US.UTF-8"}, false},
		{"linux utf8 spelling", "linux", true, map[string]string{"LC_ALL": "C.utf8"}, false},
		{"linux no locale", "linux", true, nil, false},
		{"linux C locale", "linux", true, map[string]string{"LANG": "C"}, true},
		{"LC_ALL wins over LANG", "linux", true, map[string]string{"LC_ALL": "C", "LANG": "en_US.UTF-8"}, true},
		{"darwin piped utf-8", "darwin", false, map[string]string{"LC_CTYPE": "en_US.UTF-8"}, false},
		{"dumb terminal", "linux", true, map[string]string{"TERM": "dumb"}, true},
		{"override", "linux", true, map[string]string{"KMCTL_ASCII": "1", "LANG": "en_US.UTF-8"}, true},
		{"override on windows", "windows", true, map[string]string{"KMCTL_ASCII": "1"}, true},
	} {
		got := useASCII(tc.goos, tc.console, func(k string) string { return tc.env[k] })
		if got != tc.want {
			t.Errorf("%s: useASCII = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A failure the trail already showed prints as one short line, with the error under it only in verbose mode.
func TestInstallErrorSummarisesAStepFailure(t *testing.T) {
	err := installError(fmt.Errorf("wrapped: %w", &install.StepError{N: 4, Total: 6, Label: "Installing Kubemoot", Err: errors.New("helm upgrade --install x: exit status 1")}))
	e, ok := clierr.As(err)
	if !ok || e.Message != "The install did not finish: the cause is shown above." || strings.Contains(e.Message, "helm") {
		t.Fatalf("got %v", err)
	}
	if installError(errors.New("plain")).Error() != "plain" {
		t.Fatal("an error outside the trail is untouched")
	}
}
