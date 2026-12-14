package main

import (
	"go/parser"
	"go/token"
	"testing"
)

const authPluginImport = `"k8s.io/client-go/plugin/pkg/client/auth"`

// kubectl plugins import the client-go auth plugins so cloud-provider kubeconfigs work.
func TestMainImportsTheClientAuthPlugins(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range file.Imports {
		if imp.Path.Value == authPluginImport && imp.Name != nil && imp.Name.Name == "_" {
			return
		}
	}
	t.Errorf("main.go does not blank-import %s", authPluginImport)
}
