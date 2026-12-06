//go:build !linux

package k3s

import (
	"context"
	"errors"
)

// PodShell is only implemented on Linux where k3s control-plane nodes run.
type PodShell struct {
	Cmd string
}

func ClampTermSize(cols, rows int) (int, int) {
	if cols < 20 {
		cols = 80
	} else if cols > 400 {
		cols = 400
	}
	if rows < 5 {
		rows = 24
	} else if rows > 200 {
		rows = 200
	}
	return cols, rows
}

func (m *Manager) StartPodShell(ctx context.Context, namespace, name, container string, cols, rows int) (*PodShell, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return nil, errInvalidName
	}
	if container != "" && !ValidName(container) {
		return nil, errInvalidName
	}
	return nil, errors.New("interactive pod shell requires Linux on the control-plane host")
}

func (s *PodShell) Read([]byte) (int, error)  { return 0, errors.New("unsupported OS") }
func (s *PodShell) Write([]byte) (int, error) { return 0, errors.New("unsupported OS") }
func (s *PodShell) Resize(int, int) error     { return nil }
func (s *PodShell) Close()                    {}
