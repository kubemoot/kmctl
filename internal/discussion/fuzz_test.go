package discussion

import (
	"strings"
	"testing"
)

// FuzzParseSSE feeds arbitrary bytes as a discussion event stream. It never panics, and it hands
// the handler no more events than the stream has data lines, because each event needs one.
func FuzzParseSSE(f *testing.F) {
	for _, s := range []string{
		sampleStream,
		"",
		"data: {\"type\":\"done\"}\n\n",
		"data: {\"type\":\"a\"}\ndata: {\"type\":\"b\"}\n\n",
		": keep-alive\n\ndata: not json\n\n",
		"data:{\"type\":\"done\"}",
		"data: {\"type\":\"heartbeat\"}\r\n\r\n",
		"data: {\n",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, stream string) {
		events := 0
		_ = ParseSSE(strings.NewReader(stream), func(Event) bool {
			events++
			return false
		})
		dataLines := 0
		for _, line := range strings.Split(stream, "\n") {
			if strings.HasPrefix(line, "data:") {
				dataLines++
			}
		}
		if events > dataLines {
			t.Fatalf("%d events from %d data lines in %q", events, dataLines, stream)
		}
	})
}
