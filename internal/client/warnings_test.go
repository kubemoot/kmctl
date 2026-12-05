package client

import (
	"bytes"
	"testing"

	"k8s.io/client-go/rest"
)

func TestWarningHandler_PrintsEachWarningOnceAsWarning(t *testing.T) {
	var out bytes.Buffer
	h := NewWarningHandler(&out)
	h.HandleWarningHeader(299, "-", "v1beta1 is deprecated")
	h.HandleWarningHeader(299, "-", "v1beta1 is deprecated")
	h.HandleWarningHeader(299, "-", "  second one  ")
	if want := "warning: v1beta1 is deprecated\nwarning: second one\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestWarningHandler_IgnoresWhatIsNotAMessage(t *testing.T) {
	var out bytes.Buffer
	h := NewWarningHandler(&out)
	h.HandleWarningHeader(199, "-", "miscellaneous")
	h.HandleWarningHeader(299, "-", "   ")
	if out.Len() != 0 {
		t.Errorf("wrote %q", out.String())
	}
}

func TestFactory_ConfigsCarryTheWarningHandler(t *testing.T) {
	var out bytes.Buffer
	f := NewFactory()
	f.WarningOut = &out
	cfg := f.withWarnings(newConfig())
	cfg.WarningHandler.HandleWarningHeader(299, "-", "heads up")
	if out.String() != "warning: heads up\n" {
		t.Errorf("got %q", out.String())
	}
}

func newConfig() *rest.Config { return &rest.Config{} }
