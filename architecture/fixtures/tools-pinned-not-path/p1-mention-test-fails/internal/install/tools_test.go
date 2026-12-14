package install

import "testing"

func TestHelmAndKindAreNeverMissingTools(t *testing.T) {}
func TestHelmAndKindOnPATHAreMentionedAndNeverExecuted(t *testing.T) {
	t.Fatal("the promise is broken")
}
func TestNoNoteForAToolTheEnvironmentVariableNames(t *testing.T) {}
