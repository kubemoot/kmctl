package install

import (
	"fmt"
	"regexp"

	"sigs.k8s.io/yaml"
)

// natsChartFile is the installer file that pins the NATS chart: a Chart.yaml whose nats dependency names the
// version this release was tested with (a file Dependabot bumps in the Kubemoot repository).
const natsChartFile = "nats-chart/Chart.yaml"

// natsChartName is the dependency, and the chart, the pin names.
const natsChartName = "nats"

var chartVersionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// natsChartVersion is the NATS chart version the installer files pin. A pin that is missing, names no nats
// dependency, or is not an exact version stops the install: an unpinned install gets whichever chart is
// newest, one no Kubemoot release was tested against.
func natsChartVersion(files map[string]string) (string, error) {
	text, ok := files[natsChartFile]
	if !ok {
		return "", natsPinError("the installer files lack " + natsChartFile)
	}
	var chart struct {
		Dependencies []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"dependencies"`
	}
	if err := yaml.Unmarshal([]byte(text), &chart); err != nil {
		return "", natsPinError(fmt.Sprintf("%s cannot be read (%v)", natsChartFile, err))
	}
	for _, d := range chart.Dependencies {
		if d.Name != natsChartName {
			continue
		}
		if !chartVersionRe.MatchString(d.Version) {
			return "", natsPinError(fmt.Sprintf("%s names the nats chart as [%s], not an exact version such as 2.15.3", natsChartFile, d.Version))
		}
		return d.Version, nil
	}
	return "", natsPinError(natsChartFile + " has no nats dependency")
}

func natsPinError(what string) error {
	return stop("The NATS chart is not pinned: "+what+". Nothing was changed.",
		"Use a release that pins it with --version, or point --manifests at the quickstart directory of a matching Kubemoot checkout.")
}
