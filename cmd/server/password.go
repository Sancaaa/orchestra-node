package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
)

// One reader for the whole run: two reads from a pipe through two readers would
// lose what the first one had buffered.
var stdin = bufio.NewReader(os.Stdin)

// readPassword shows the prompt and reads one line without echo on a terminal.
// When stdin is a pipe (for scripts), it reads one line as it is. Uses only the
// standard library (hideInput in password_*.go) instead of adding x/term (OD-08).
func readPassword(prompt string) (password string, interactive bool, err error) {
	fmt.Fprint(os.Stderr, prompt)

	restore, hideErr := hideInput()
	interactive = hideErr == nil
	if interactive {
		interrupted := make(chan os.Signal, 1)
		signal.Notify(interrupted, os.Interrupt)
		defer signal.Stop(interrupted)
		go func() {
			if _, ok := <-interrupted; ok {
				restore()
				fmt.Fprintln(os.Stderr)
				os.Exit(130)
			}
		}()
	}

	line, readErr := stdin.ReadString('\n')
	if interactive {
		restore()
		fmt.Fprintln(os.Stderr)
	}
	if readErr != nil && !(errors.Is(readErr, io.EOF) && line != "") {
		return "", interactive, fmt.Errorf("read the password: %w", readErr)
	}
	return strings.TrimRight(line, "\r\n"), interactive, nil
}
