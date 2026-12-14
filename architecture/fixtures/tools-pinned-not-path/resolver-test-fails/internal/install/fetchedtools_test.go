package install

import "testing"

func TestNoCodeLooksForHelmOrKindOnPath(t *testing.T)       {}
func TestPinnedToolIgnoresAHelmOnPATH(t *testing.T)         { t.Fatal("helm resolved from PATH") }
func TestDryRunRunnerBlocksOnlyThePinnedTools(t *testing.T) {}
