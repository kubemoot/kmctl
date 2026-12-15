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
	"strconv"
	"strings"

	"github.com/kubemoot/kmoot/internal/clierr"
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
	body, err := json.Marshal(map[string]any{fieldModel: name, "stream": true})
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
	name := r.model.Pick.PullName()
	ctx, cancel := context.WithTimeout(ctx, r.in.O.download())
	defer cancel()
	err := r.in.D.PullModel(ctx, r.model.Host.URL, name, r.in.UI.Report)
	if err == nil {
		return nil
	}
	return clierr.New(fmt.Sprintf("Ollama could not download %s: %v. Nothing was changed in the cluster.", name, err),
		fmt.Sprintf("Check that Ollama is running and the name is right, or download it yourself (ollama pull %s), then run kubectl kmoot install again. --download-timeout raises the time allowed (now %s).",
			name, r.in.O.download()), err)
}

// pullLabel is the words of the download step.
func (r *run) pullLabel() string {
	return fmt.Sprintf("Downloading %s (%s)", r.model.Pick.PullName(), strings.TrimPrefix(r.model.Pick.DownloadText(), "download "))
}

// ollamaNumCtx reads the num_ctx of a model on the Ollama at base (POST /api/show, "parameters"). exists is
// false when Ollama does not have the model; num is 0 when the model sets no window.
func (d *Deps) ollamaNumCtx(ctx context.Context, base, model string) (num int, exists bool) {
	body, _ := json.Marshal(map[string]string{fieldModel: model})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/api/show", bytes.NewReader(body))
	if err != nil {
		return 0, false
	}
	resp, err := d.HTTP.Do(req)
	if err != nil {
		return 0, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, false
	}
	var show struct {
		Parameters string `json:"parameters"`
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = json.Unmarshal(data, &show)
	return parseNumCtx(show.Parameters), true
}

// parseNumCtx reads "num_ctx 16384" from the parameters text /api/show returns, one parameter a line.
func parseNumCtx(parameters string) int {
	for _, line := range strings.Split(parameters, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "num_ctx" {
			n, _ := strconv.Atoi(fields[1])
			return n
		}
	}
	return 0
}

// CreateContextCopy asks the Ollama at base to create name as a copy of from with num_ctx set
// (POST /api/create), and waits for the stream to say success.
func (d *Deps) CreateContextCopy(ctx context.Context, base, from, name string, numCtx int) error {
	body, err := json.Marshal(map[string]any{fieldModel: name, "from": from, "parameters": map[string]any{"num_ctx": numCtx}, "stream": true})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/api/create", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Transport: d.HTTP.Transport}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("the Ollama server answered %s: %s", resp.Status, strings.TrimSpace(string(text)))
	}
	return readPullStream(resp.Body, func(Measure) { /* a pull nobody watches reports nothing */ })
}

// DeleteOllamaModel asks the Ollama at base to delete a model (DELETE /api/delete).
func (d *Deps) DeleteOllamaModel(ctx context.Context, base, name string) error {
	body, _ := json.Marshal(map[string]string{fieldModel: name})
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, strings.TrimRight(base, "/")+"/api/delete", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := d.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("the Ollama server answered %s", resp.Status)
	}
	return nil
}

// createCopy makes the copy of the model with the context window set, after the download and before
// anything in the cluster changes. It stops with the way to retry.
func (r *run) createCopy(ctx context.Context) error {
	p := r.model.Pick
	ctx, cancel := context.WithTimeout(ctx, r.in.O.download())
	defer cancel()
	err := r.in.D.CreateContextCopy(ctx, r.model.Host.URL, p.Base, p.Primary(), p.Context)
	if err == nil {
		return nil
	}
	return clierr.New(fmt.Sprintf("Ollama could not configure %s from %s with a context window of %d tokens: %v. Nothing was changed in the cluster.", p.Primary(), p.Base, p.Context, err),
		fmt.Sprintf("Check that Ollama is running and has %s (ollama pull %s), then run kubectl kmoot install again.", p.Base, p.Base), err)
}

// copyLabel is the words of the step that creates the copy.
func (r *run) copyLabel() string {
	p := r.model.Pick
	return fmt.Sprintf("%s %s for Kubemoot (%dk context)", p.copyVerb(true), p.Base, p.Context/1024)
}
