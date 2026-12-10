package install

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/kubemoot/kmctl/internal/clierr"
)

// pullLine is one line of the stream Ollama's /api/pull answers with.
type pullLine struct {
	Status    string `json:"status"`
	Digest    string `json:"digest"`
	Total     int64  `json:"total"`
	Completed int64  `json:"completed"`
	Error     string `json:"error"`
}

// pullProgress adds up the layers of a pull: each layer reports its own total and completed bytes.
type pullProgress struct {
	total, done map[string]int64
}

func newPullProgress() *pullProgress {
	return &pullProgress{total: map[string]int64{}, done: map[string]int64{}}
}

// add takes one line and returns the whole pull's reading, and false when the line carries none.
func (p *pullProgress) add(l pullLine) (Measure, bool) {
	if l.Digest == "" || l.Total <= 0 {
		return Measure{}, false
	}
	p.total[l.Digest], p.done[l.Digest] = l.Total, l.Completed
	var m Measure
	for d, t := range p.total {
		m.Total += t
		m.Done += p.done[d]
	}
	m.Bytes = true
	return m, true
}

// PullModel asks the Ollama at base to download a model and reports its progress, until the stream says
// success. The stream ends on its own state; ctx only bounds it (the download timeout).
func (d *Deps) PullModel(ctx context.Context, base, name string, report func(Measure)) error {
	body, err := json.Marshal(map[string]any{"model": name, "stream": true})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/api/pull", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// No client timeout: a model is gigabytes. The context carries the download timeout.
	resp, err := (&http.Client{Transport: d.HTTP.Transport}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("the Ollama server answered %s: %s", resp.Status, strings.TrimSpace(string(text)))
	}
	return readPullStream(resp.Body, report)
}

// readPullStream reads the lines of a pull. An error line, or a stream that ends before "success", fails.
func readPullStream(r io.Reader, report func(Measure)) error {
	progress := newPullProgress()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var l pullLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		if l.Error != "" {
			return errors.New(l.Error)
		}
		if m, ok := progress.add(l); ok {
			report(m)
		}
		if l.Status == "success" {
			return nil
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return errors.New("the download ended before Ollama said it was done")
}

// pull downloads the chosen model to the host Ollama, before anything in the cluster changes, so a failed
// download leaves nothing behind. It stops with the way to retry.
func (r *run) pull(ctx context.Context) error {
	name := r.model.Pick.Primary()
	ctx, cancel := context.WithTimeout(ctx, r.in.O.download())
	defer cancel()
	err := r.in.D.PullModel(ctx, r.model.Host.URL, name, r.in.UI.Report)
	if err == nil {
		return nil
	}
	return clierr.New(fmt.Sprintf("Ollama could not download %s: %v. Nothing was changed in the cluster.", name, err),
		fmt.Sprintf("Check that Ollama is running and the name is right, or download it yourself (ollama pull %s), then run kmctl install again. --download-timeout raises the time allowed (now %s).",
			name, r.in.O.download()), err)
}

// pullLabel is the words of the download step.
func (r *run) pullLabel() string {
	return fmt.Sprintf("Downloading the model %s to Ollama on this machine (%s)", r.model.Pick.Primary(), r.model.Pick.DownloadText())
}
