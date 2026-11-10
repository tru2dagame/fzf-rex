package tests

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// The harness reads Rex's public JSON responses independently of the command's
// private implementation. Include only fields needed for these assertions.
type blockInfo struct {
	BlockID string `json:"block_id"`
	Label   string `json:"label"`
}

type layerInfo struct {
	Blocks []blockInfo `json:"blocks"`
	Kind   string      `json:"kind"`
	Bounds []float64   `json:"bounds"`
}

type windowInfo struct {
	FocusedBlockID string      `json:"focused_block_id"`
	Layers         []layerInfo `json:"layers"`
}

type sessionView struct {
	Windows []windowInfo `json:"windows"`
}

type createdBlocks struct {
	BlockIDs []string `json:"block_ids"`
}

func atomicJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func readJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }
func touch(path string) error { return os.WriteFile(path, nil, 0600) }

func processStatus(err error) int {
	if err == nil {
		return 0
	}
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		if status, ok := exited.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal())
		}
		return exited.ExitCode()
	}
	return 2
}
