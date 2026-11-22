//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
)

// hideInput turns off terminal echo on stdin with stty and returns a restore
// function. Fixed arguments only, no shell. An error means stdin is not a tty.
func hideInput() (restore func(), err error) {
	get := exec.Command("stty", "-g")
	get.Stdin = os.Stdin
	saved, err := get.Output()
	if err != nil {
		return nil, err
	}
	state := strings.TrimSpace(string(saved))
	if state == "" {
		return nil, errors.New("stty gave no settings")
	}

	off := exec.Command("stty", "-echo")
	off.Stdin = os.Stdin
	if err := off.Run(); err != nil {
		return nil, err
	}
	return func() {
		back := exec.Command("stty", state)
		back.Stdin = os.Stdin
		_ = back.Run()
	}, nil
}
