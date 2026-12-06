package web

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

// sseWriter turns the text a task prints into Server-Sent Events: one event for
// each line. A task writes arbitrary pieces ("Down", "loading...\nnext"), so it
// keeps what is not yet a whole line and waits for the rest.
//
// The mutex is there because a command's output and its errors can come from two
// goroutines (the ssh package does this).
type sseWriter struct {
	mu       sync.Mutex
	w        http.ResponseWriter
	flusher  http.Flusher
	partial  []byte
	commands []string
}

func (s *sseWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.partial = append(s.partial, p...)
	for {
		end := bytes.IndexByte(s.partial, '\n')
		if end < 0 {
			break
		}
		line := strings.TrimRight(string(s.partial[:end]), "\r")
		if cmd, ok := strings.CutPrefix(line, "$ "); ok && cmd != "" {
			s.commands = append(s.commands, cmd)
		}
		s.send("", line)
		s.partial = s.partial[end+1:]
	}
	s.flusher.Flush()
	return len(p), nil
}

// send writes one event. A message with several lines becomes several data:
// lines, which the browser joins again.
func (s *sseWriter) send(event, data string) {
	if event != "" {
		fmt.Fprintf(s.w, "event: %s\n", event)
	}
	for _, line := range strings.Split(data, "\n") {
		fmt.Fprintf(s.w, "data: %s\n", line)
	}
	fmt.Fprint(s.w, "\n")
}

// finish sends what is left over and then the last event: "done", or "error"
// with the reason.
func (s *sseWriter) finish(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.partial) > 0 {
		s.send("", string(s.partial))
		s.partial = nil
	}
	if err != nil {
		s.send("error", err.Error())
	} else {
		s.send("done", "ok")
	}
	s.flusher.Flush()
}

// comment writes an SSE comment line (ignored by clients, prevents idle proxy timeouts).
func (s *sseWriter) comment(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.w, ": %s\n\n", text)
	s.flusher.Flush()
}
