package krewtmpl

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Metadata is what GoReleaser writes to dist/metadata.json about a build.
type Metadata struct {
	Tag     string `json:"tag"`
	Version string `json:"version"`
}

// ReadMetadata reads dist/metadata.json of a GoReleaser build. The tag is what the archive names carry; the version is
// what the binary is stamped with (they differ in a snapshot).
func ReadMetadata(dist string) (Metadata, error) {
	var m Metadata
	data, err := os.ReadFile(filepath.Join(dist, "metadata.json"))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("%s/metadata.json: %w", dist, err)
	}
	if m.Tag == "" || m.Version == "" {
		return m, fmt.Errorf("%s/metadata.json names no tag or no version", dist)
	}
	return m, nil
}
