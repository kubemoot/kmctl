// Command krewrender renders the krew manifest template for a GoReleaser build in dist/, or prints one field of its
// metadata. scripts/krew-install-test.sh and the Publish Release dry run call it; the rendering is internal/krewtmpl.
//
//	krewrender render -template .krew.yaml -dist dist -out kmoot.yaml [-missing-ok] [-tag vX.Y.Z]
//	krewrender metadata -dist dist tag|version
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/kubemoot/kmctl/internal/krewtmpl"
)

const (
	cmdRender   = "render"
	cmdMetadata = "metadata"
	fieldTag    = "tag"
	fieldVer    = "version"
	flagDist    = "dist"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "krewrender:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: krewrender render|metadata ...")
	}
	switch args[0] {
	case cmdRender:
		return render(args[1:], stdout)
	case cmdMetadata:
		return metadata(args[1:], stdout)
	}
	return fmt.Errorf("unknown command %q (want %s or %s)", args[0], cmdRender, cmdMetadata)
}

func render(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet(cmdRender, flag.ContinueOnError)
	template := fs.String("template", ".krew.yaml", "the manifest template")
	dist := fs.String(flagDist, "dist", "the GoReleaser output directory holding the archives and metadata.json")
	out := fs.String("out", "", "the manifest to write (default: standard output)")
	tag := fs.String("tag", "", "the release tag (default: the tag in metadata.json)")
	missingOK := fs.Bool("missing-ok", false, "an archive that was not built gets a zero checksum instead of an error")
	if err := fs.Parse(args); err != nil {
		return err
	}
	text, err := os.ReadFile(*template)
	if err != nil {
		return err
	}
	if *tag == "" {
		m, err := krewtmpl.ReadMetadata(*dist)
		if err != nil {
			return err
		}
		*tag = m.Tag
	}
	rendered, err := krewtmpl.Render(string(text), *tag, krewtmpl.DistSHA(*dist, *missingOK))
	if err != nil {
		return err
	}
	if *out == "" {
		_, err = stdout.Write(rendered)
		return err
	}
	return os.WriteFile(*out, rendered, 0o644)
}

func metadata(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet(cmdMetadata, flag.ContinueOnError)
	dist := fs.String(flagDist, "dist", "the GoReleaser output directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: krewrender metadata -dist DIR tag|version")
	}
	m, err := krewtmpl.ReadMetadata(*dist)
	if err != nil {
		return err
	}
	switch fs.Arg(0) {
	case fieldTag:
		_, err = fmt.Fprintln(stdout, m.Tag)
	case fieldVer:
		_, err = fmt.Fprintln(stdout, m.Version)
	default:
		err = fmt.Errorf("unknown field %q (want %s or %s)", fs.Arg(0), fieldTag, fieldVer)
	}
	return err
}
