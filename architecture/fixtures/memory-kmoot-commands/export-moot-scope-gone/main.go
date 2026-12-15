package main

import (
	"fmt"
	"os"
	"strings"
)

var helps = map[string]string{
	"memory": `Available Commands:
  export     the export command
  import     the import command
  add        the add command
  edit       the edit command
  delete     the delete command
  clear      the clear command
`,
	"memory export": `Usage:
  kmoot memory export CREW [flags]

Flags:
      --scope string   Scope to export: crew or person
      --dir string   the dir
      --report string   the report
      --origin string   the origin
`,
	"memory import": `Usage:
  kmoot memory import CREW [flags]

Flags:
      --file string   the file
      --scope string   the scope
      --dry-run string   the dry-run
`,
	"memory add": `Usage:
  kmoot memory add CREW [flags]

Flags:
      --scope string   the scope
      --from-file string   the from-file
      --dry-run string   the dry-run
`,
	"memory edit": `Usage:
  kmoot memory edit CREW [flags]

Flags:
      --scope string   the scope
      --from-file string   the from-file
      --dry-run string   the dry-run
`,
	"memory delete": `Usage:
  kmoot memory delete CREW [flags]

Flags:
      --scope string   the scope
      --dry-run string   the dry-run
      --yes string   the yes
`,
	"memory clear": `Usage:
  kmoot memory clear CREW [flags]

Flags:
      --scope string   the scope
      --dry-run string   the dry-run
      --yes string   the yes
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
