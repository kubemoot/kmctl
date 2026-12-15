//go:build integration

// Package integration holds drift-detection tests (Tier 2). They run against the
// CURRENT Kubemoot CRDs, not a live cluster, so they catch CRD/GVR/schema drift
// without the operator. Build-tagged `integration` so per-push CI never runs them;
// a scheduled workflow does. Point KMOOT_CRD_DIR at the kubemoot CRD bases dir.
package integration

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kubemoot/kmoot/internal/resource"
	apiext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

func crdDir(t *testing.T) string {
	t.Helper()
	d := os.Getenv("KMOOT_CRD_DIR")
	if d == "" {
		t.Skip("KMOOT_CRD_DIR not set; point it at the kubemoot operator CRD bases dir")
	}
	return d
}

func loadCRD(t *testing.T, dir, file string) apiext.CustomResourceDefinition {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		t.Fatalf("read CRD %s: %v", file, err)
	}
	var crd apiext.CustomResourceDefinition
	if err := yaml.Unmarshal(b, &crd); err != nil {
		t.Fatalf("parse CRD %s: %v", file, err)
	}
	return crd
}

// kindCRD pairs a kmoot Kind with its CRD file.
type kindCRD struct {
	kind resource.Kind
	file string
}

func allKinds() []kindCRD {
	return []kindCRD{
		{resource.Crew, "kubemoot.ai_crews.yaml"},
		{resource.Agent, "kubemoot.ai_agents.yaml"},
		{resource.PromptModule, "kubemoot.ai_promptmodules.yaml"},
		{resource.ModelServer, "kubemoot.ai_modelservers.yaml"},
		{resource.Model, "kubemoot.ai_models.yaml"},
		{resource.CrewFitnessSuite, "kubemoot.ai_crewfitnesssuites.yaml"},
		{resource.CrewFitness, "kubemoot.ai_crewfitnesses.yaml"},
		{resource.Moot, "kubemoot.ai_moots.yaml"},
	}
}

// TestContract_GVR asserts kmoot's GroupVersionResource for each kind still
// matches the CRD (catches plural/group/version renames that silently break the
// dynamic client).
func TestContract_GVR(t *testing.T) {
	dir := crdDir(t)
	for _, kc := range allKinds() {
		crd := loadCRD(t, dir, kc.file)
		gvr := kc.kind.GVR()
		if crd.Spec.Group != gvr.Group {
			t.Errorf("%s: group drift - kmoot %q, CRD %q", kc.kind.Singular, gvr.Group, crd.Spec.Group)
		}
		if crd.Spec.Names.Plural != gvr.Resource {
			t.Errorf("%s: plural drift - kmoot %q, CRD %q", kc.kind.Singular, gvr.Resource, crd.Spec.Names.Plural)
		}
		if !servesVersion(crd, gvr.Version) {
			t.Errorf("%s: CRD no longer serves version %q", kc.kind.Singular, gvr.Version)
		}
	}
}

// TestContract_Columns asserts every kmoot table-column field-path still exists
// in the CRD's openAPI schema (catches status-field renames like status.ready ->
// status.isReady that would render every cell as <none>).
func TestContract_Columns(t *testing.T) {
	dir := crdDir(t)
	for _, kc := range allKinds() {
		crd := loadCRD(t, dir, kc.file)
		schema := versionSchema(crd, kc.kind.GVR().Version)
		if schema == nil {
			t.Errorf("%s: no openAPI schema for version", kc.kind.Singular)
			continue
		}
		for _, col := range append(slices.Clone(kc.kind.Columns), kc.kind.Wide...) {
			if strings.HasPrefix(col.Path, "metadata.") {
				continue // metadata fields are standard, not in the CRD's own properties
			}
			if !schemaHasPath(schema, strings.Split(col.Path, ".")) {
				t.Errorf("%s: column %q path %q not found in CRD schema - drift?", kc.kind.Singular, col.Header, col.Path)
			}
		}
	}
}

// TestContract_SuiteResults asserts every CrewFitnessSuite status field
// `kubectl kmoot fitness get` reads for its results section exists in the CRD schema.
func TestContract_SuiteResults(t *testing.T) {
	dir := crdDir(t)
	crd := loadCRD(t, dir, "kubemoot.ai_crewfitnesssuites.yaml")
	schema := versionSchema(crd, resource.CrewFitnessSuite.GVR().Version)
	if schema == nil {
		t.Fatal("crewfitnesssuite: no openAPI schema for version")
	}
	for _, path := range resource.SuiteResultPaths {
		if !schemaHasPath(schema, strings.Split(path, ".")) {
			t.Errorf("crewfitnesssuite: results path %q not found in CRD schema - drift?", path)
		}
	}
}

// TestContract_Calibration asserts every ModelServer status field `kubectl kmoot model get`
// reads for its calibration section exists in the CRD schema.
func TestContract_Calibration(t *testing.T) {
	dir := crdDir(t)
	crd := loadCRD(t, dir, "kubemoot.ai_modelservers.yaml")
	schema := versionSchema(crd, resource.ModelServer.GVR().Version)
	if schema == nil {
		t.Fatal("modelserver: no openAPI schema for version")
	}
	for _, path := range resource.CalibrationPaths {
		if !schemaHasPath(schema, strings.Split(path, ".")) {
			t.Errorf("modelserver: calibration path %q not found in CRD schema - drift?", path)
		}
	}
}

// TestContract_CrewDetails asserts every Crew status field `kubectl kmoot crew get` reads
// for its capacity and retention sections exists in the CRD schema.
func TestContract_CrewDetails(t *testing.T) {
	dir := crdDir(t)
	crd := loadCRD(t, dir, "kubemoot.ai_crews.yaml")
	schema := versionSchema(crd, resource.Crew.GVR().Version)
	if schema == nil {
		t.Fatal("crew: no openAPI schema for version")
	}
	for _, path := range resource.CrewDetailPaths {
		if !schemaHasPath(schema, strings.Split(path, ".")) {
			t.Errorf("crew: details path %q not found in CRD schema - drift?", path)
		}
	}
}

// TestContract_Catalog asserts every ModelServer status field `kubectl kmoot model list`
// and the `kubectl kmoot crew init` catalog check read exists in the CRD schema.
func TestContract_Catalog(t *testing.T) {
	dir := crdDir(t)
	crd := loadCRD(t, dir, "kubemoot.ai_modelservers.yaml")
	schema := versionSchema(crd, resource.ModelServer.GVR().Version)
	if schema == nil {
		t.Fatal("modelserver: no openAPI schema for version")
	}
	for _, path := range resource.CatalogPaths {
		if !schemaHasPath(schema, strings.Split(path, ".")) {
			t.Errorf("modelserver: catalog path %q not found in CRD schema - drift?", path)
		}
	}
}

// TestContract_ModelAdd asserts the Model fields `kubectl kmoot model add` writes exist,
// and that its check of --parameters is the CRD's own pattern.
func TestContract_ModelAdd(t *testing.T) {
	dir := crdDir(t)
	crd := loadCRD(t, dir, "kubemoot.ai_models.yaml")
	schema := versionSchema(crd, resource.Model.GVR().Version)
	if schema == nil {
		t.Fatal("model: no openAPI schema for version")
	}
	for _, path := range resource.ModelAddPaths {
		if !schemaHasPath(schema, strings.Split(path, ".")) {
			t.Errorf("model: path %q not found in CRD schema - drift?", path)
		}
	}
	params := schema.Properties["spec"].Properties["parameters"]
	if params.Pattern != resource.ParameterCountPattern {
		t.Errorf("model: spec.parameters pattern is %q in the CRD, kmoot checks %q", params.Pattern, resource.ParameterCountPattern)
	}
}

func servesVersion(crd apiext.CustomResourceDefinition, version string) bool {
	for _, v := range crd.Spec.Versions {
		if v.Name == version && v.Served {
			return true
		}
	}
	return false
}

func versionSchema(crd apiext.CustomResourceDefinition, version string) *apiext.JSONSchemaProps {
	for _, v := range crd.Spec.Versions {
		if v.Name == version && v.Schema != nil {
			return v.Schema.OpenAPIV3Schema
		}
	}
	return nil
}

func schemaHasPath(schema *apiext.JSONSchemaProps, parts []string) bool {
	cur := schema
	for _, p := range parts {
		if cur != nil && cur.Type == "array" && cur.Items != nil {
			cur = cur.Items.Schema // a path through a list continues in its items
		}
		if cur == nil {
			return false
		}
		next, ok := cur.Properties[p]
		if !ok {
			return false
		}
		cur = &next
	}
	return true
}
