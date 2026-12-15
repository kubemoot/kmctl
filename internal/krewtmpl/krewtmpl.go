// Package krewtmpl renders the krew plugin manifest template (.krew.yaml) the way the krew-release-bot does: the release
// tag is the only value, and addURIAndSha turns an archive address into the uri and sha256 lines of one platform. It is
// the one copy of that rendering: the manifest test, the install test script and the release dry run all use it, each
// with its own way of finding a checksum.
package krewtmpl

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"text/template"
)

// ZeroSHA stands in for the checksum of an archive that was not built (a single-platform snapshot): a well-formed
// sha256 that matches no file.
const ZeroSHA = "0000000000000000000000000000000000000000000000000000000000000000"

// SHAFunc finds the sha256 of the archive at uri, the address after the tag was put in.
type SHAFunc func(uri string) (string, error)

// FixedSHA answers sum for every archive (a test that downloads nothing).
func FixedSHA(sum string) SHAFunc {
	return func(string) (string, error) { return sum, nil }
}

// DistSHA hashes the file of the same name in dist, as the bot hashes the download. An archive that is not in dist is an
// error, or ZeroSHA when missingOK (a snapshot built for one platform).
func DistSHA(dist string, missingOK bool) SHAFunc {
	return func(uri string) (string, error) {
		sum, err := FileSHA256(filepath.Join(dist, path.Base(uri)))
		if errors.Is(err, os.ErrNotExist) && missingOK {
			return ZeroSHA, nil
		}
		return sum, err
	}
}

// FileSHA256 is the hex sha256 of a file.
func FileSHA256(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type values struct{ TagName string }

// Render renders text for tag. addURIAndSha(url, tag) renders url with the tag, asks sha for the checksum of that
// address, and returns "uri: <address>" and "sha256: <sum>" on two lines, as the bot does.
func Render(text, tag string, sha SHAFunc) ([]byte, error) {
	funcs := template.FuncMap{"addURIAndSha": func(url, tagName string) (string, error) {
		uri, err := renderURL(url, tagName)
		if err != nil {
			return "", err
		}
		sum, err := sha(uri)
		if err != nil {
			return "", fmt.Errorf("the checksum of %s: %w", uri, err)
		}
		return fmt.Sprintf("uri: %s\n    sha256: %s", uri, sum), nil
	}}
	tmpl, err := template.New("krew").Funcs(funcs).Parse(text)
	if err != nil {
		return nil, fmt.Errorf("parse the template: %w", err)
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, values{tag}); err != nil {
		return nil, fmt.Errorf("render the template: %w", err)
	}
	return out.Bytes(), nil
}

// renderURL puts the tag into an address that is itself a template.
func renderURL(url, tag string) (string, error) {
	inner, err := template.New("url").Parse(url)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := inner.Execute(&buf, values{tag}); err != nil {
		return "", err
	}
	return buf.String(), nil
}
