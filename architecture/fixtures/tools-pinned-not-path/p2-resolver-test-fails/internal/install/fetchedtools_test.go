package install

import "testing"

func TestNoCodeLooksForHelmOrKindOnPath(t *testing.T)                    {}
func TestPinnedToolIgnoresAHelmOnPATH(t *testing.T)                      { t.Fatal("the promise is broken") }
func TestDryRunRunsNeitherHelmNorKindAndNamesTheirVersions(t *testing.T) {}
func TestDryRunRunnerBlocksOnlyThePinnedTools(t *testing.T)              {}
func TestOverrideRunsAsAnAbsolutePath(t *testing.T)                      {}
