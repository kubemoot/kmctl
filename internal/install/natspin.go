package install

import (
	"fmt"
	"net/url"
	"regexp"

	"sigs.k8s.io/yaml"
)

// natsChartFile is the installer file that pins the NATS chart: a Chart.yaml whose nats dependency names the
// repository and the version this release was tested with (a file Dependabot bumps in the Kubemoot repository).
// It is the one source of both: the installer holds no repository address of its own.
const natsChartFile = "nats-chart/Chart.yaml"

// natsChartName is the dependency, and the chart, the pin names.
const natsChartName = "nats"

var chartVersionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// ChartPin is a chart the installer files pin: where it is served and the exact version.
type ChartPin struct {
	Repository string
	Version    string
}

// natsChartPin is the NATS chart the installer files pin. A pin that is missing, names no nats dependency, has
// no https repository, or is not an exact version stops the install: an unpinned install gets whichever chart
// is newest, one no Kubemoot release was tested against.
func natsChartPin(files map[string]string) (ChartPin, error) {
	text, ok := files[natsChartFile]
	if !ok {
		return ChartPin{}, natsPinError("the installer files lack " + natsChartFile)
	}
	var chart struct {
		Dependencies []struct {
			Name       string `json:"name"`
			Version    string `json:"version"`
			Repository string `json:"repository"`
		} `json:"dependencies"`
	}
	if err := yaml.Unmarshal([]byte(text), &chart); err != nil {
		return ChartPin{}, natsPinError(fmt.Sprintf("%s cannot be read (%v)", natsChartFile, err))
	}
	for _, d := range chart.Dependencies {
		if d.Name != natsChartName {
			continue
		}
		if !chartVersionRe.MatchString(d.Version) {
			return ChartPin{}, natsPinError(fmt.Sprintf("%s names the nats chart as [%s], not an exact version such as 2.15.3", natsChartFile, d.Version))
		}
		if u, err := url.Parse(d.Repository); err != nil || u.Scheme != schemeHTTPS || u.Host == "" {
			return ChartPin{}, natsPinError(fmt.Sprintf("%s names the nats chart repository as [%s], not an https address", natsChartFile, d.Repository))
		}
		return ChartPin{Repository: d.Repository, Version: d.Version}, nil
	}
	return ChartPin{}, natsPinError(natsChartFile + " has no nats dependency")
}

func natsPinError(what string) error {
	return stop("The NATS chart is not pinned: "+what+". Nothing was changed.",
		"Use a release that pins it with --version, or point --manifests at the quickstart directory of a matching Kubemoot checkout.")
}
