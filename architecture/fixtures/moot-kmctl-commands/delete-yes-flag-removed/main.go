package main

import (
	"fmt"
	"os"
	"strings"
)

var helps = map[string]string{
	"moot": `Available Commands:
  list       the list command
  get        the get command
  describe   the describe command
  create     the create command
  delete     the delete command
`,
	"moot list": `Usage:
  kmctl moot list [flags]

Flags:
      --output string   the output
`,
	"moot get": `Usage:
  kmctl moot get NAME [flags]

Flags:
      --output string   the output
`,
	"moot describe": `Usage:
  kmctl moot describe NAME [flags]
`,
	"moot create": `Usage:
  kmctl moot create NAME [flags]

Flags:
      --namespace-pattern string   the namespace-pattern
      --dry-run string   the dry-run
`,
	"moot delete": `Usage:
  kmctl moot delete NAME [flags]

Flags:
      --dry-run string   the dry-run
`,
}

func main() {
	key := strings.Join(os.Args[1:len(os.Args)-1], " ") // drop --help
	if h, ok := helps[key]; ok {
		fmt.Print(h)
		return
	}
	fmt.Fprintf(os.Stderr, "unknown command %q\n", key)
	os.Exit(1)
}
