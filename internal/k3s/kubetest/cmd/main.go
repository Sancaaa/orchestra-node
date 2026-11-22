package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"
)

type rule struct {
	Match    []string `json:"match"`
	Stdout   string   `json:"stdout"`
	Stderr   string   `json:"stderr"`
	ExitCode int      `json:"exit_code"`
	DelayMs  int      `json:"delay_ms"`
}

type call struct {
	Args  []string `json:"args"`
	Stdin string   `json:"stdin,omitempty"`
}

func main() {
	stdinBytes, _ := io.ReadAll(os.Stdin)
	args := os.Args[1:]

	if logPath := os.Getenv("KUBESTUB_LOG"); logPath != "" {
		if line, err := json.Marshal(call{Args: args, Stdin: string(stdinBytes)}); err == nil {
			if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				_, _ = f.Write(append(line, '\n'))
				_ = f.Close()
			}
		}
	}

	raw, err := os.ReadFile(os.Getenv("KUBESTUB_RULES"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "kubestub: read rules: %v\n", err)
		os.Exit(1)
	}
	var rules []rule
	if err := json.Unmarshal(raw, &rules); err != nil {
		fmt.Fprintf(os.Stderr, "kubestub: parse rules: %v\n", err)
		os.Exit(1)
	}

	for _, r := range rules {
		if matchesPrefix(args, r.Match) {
			if r.DelayMs > 0 {
				time.Sleep(time.Duration(r.DelayMs) * time.Millisecond)
			}
			if r.Stdout != "" {
				_, _ = io.WriteString(os.Stdout, r.Stdout)
			}
			if r.Stderr != "" {
				_, _ = io.WriteString(os.Stderr, r.Stderr)
			}
			os.Exit(r.ExitCode)
		}
	}
	fmt.Fprintf(os.Stderr, "kubestub: unexpected args: %v\n", args)
	os.Exit(1)
}

func matchesPrefix(args, prefix []string) bool {
	if len(args) < len(prefix) {
		return false
	}
	for i := range prefix {
		if args[i] != prefix[i] {
			return false
		}
	}
	return true
}
