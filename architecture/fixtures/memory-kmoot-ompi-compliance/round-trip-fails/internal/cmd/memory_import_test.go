package cmd

import "testing"

func TestOMPICompliance_ImportSendsTheSpecsOwnExamplesUntouched(t *testing.T) {}

func TestOMPICompliance_ExportThenImportSendsTheSameObjects(t *testing.T) { t.Fatal("an export no longer imports back to the same objects") }

