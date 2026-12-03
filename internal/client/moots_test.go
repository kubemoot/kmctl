package client

import (
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestDecodeMootList(t *testing.T) {
	moots, err := decodeMootList([]byte(`{"kind":"MootList","items":[{"metadata":{"name":"pilot"},"status":{"namespace":"pilot"}},{"metadata":{"name":"hello"}}]}`))
	if err != nil || len(moots) != 2 || moots[0].GetName() != "pilot" || moots[1].GetName() != "hello" {
		t.Fatalf("%v %v", moots, err)
	}
	empty, err := decodeMootList([]byte(`{"kind":"MootList","items":[]}`))
	if err != nil || len(empty) != 0 {
		t.Fatalf("an empty list is not an error: %v %v", empty, err)
	}
	if _, err := decodeMootList([]byte(`<html>`)); err == nil {
		t.Error("an answer that is not a MootList must be an error")
	}
}

func TestIsMootListForbidden(t *testing.T) {
	gr := schema.GroupResource{Group: "reports.kubemoot.ai", Resource: "moots"}
	cases := map[string]struct {
		err  error
		want bool
	}{
		"forbidden":    {apierrors.NewForbidden(gr, "", errors.New("no")), true},
		"unauthorized": {apierrors.NewUnauthorized("no"), true},
		"wrapped":      {errors.Join(errors.New("list"), apierrors.NewForbidden(gr, "", errors.New("no"))), true},
		"not found":    {apierrors.NewNotFound(gr, "x"), false},
		"plain":        {errors.New("connection refused"), false},
		"http":         {&apierrors.StatusError{}, false},
	}
	for name, c := range cases {
		if got := IsMootListForbidden(c.err); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
