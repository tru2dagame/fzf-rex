package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var startTimeout = 12 * time.Second

type manifest struct {
	Env    map[string]string `json:"env,omitempty"`
	Args   []string          `json:"args,omitempty"`
	Cwd    string            `json:"cwd"`
	Fzf    string            `json:"fzf"`
	Piped  bool              `json:"piped"`
	Parent int               `json:"parent"`
	// Raw forms preserve non-UTF-8 bytes in exported variables and argv.
	RawEnv  []byte   `json:"raw_env,omitempty"`
	RawArgs [][]byte `json:"raw_args,omitempty"`
	RawCwd  []byte   `json:"raw_cwd,omitempty"`
}
type workerResult struct {
	Status int    `json:"status"`
	Error  string `json:"error,omitempty"`
}
type workerIdentity struct {
	BlockID string `json:"block_id"`
}

func atomicJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err = os.WriteFile(path+".new", data, 0600); err != nil {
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
func parentAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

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

type childProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	code int
}

func startChild(cmd *exec.Cmd) (*childProcess, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	child := &childProcess{cmd: cmd, done: make(chan struct{})}
	go func() { child.code = processStatus(cmd.Wait()); close(child.done) }()
	return child, nil
}
func (child *childProcess) stop() {
	if child == nil {
		return
	}
	select {
	case <-child.done:
		return
	default:
	}
	_ = child.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-child.done:
	case <-time.After(time.Second):
		_ = child.cmd.Process.Kill()
		<-child.done
	}
}

func worker(directory string) (status int) {
	var state manifest
	manifestPath := filepath.Join(directory, "manifest.json")
	if err := readJSON(manifestPath, &state); err != nil {
		fmt.Fprintln(os.Stderr, "fzf-rex: cannot load native worker manifest")
		return 2
	}
	// Keep exported variables in memory only once this worker has loaded them.
	if err := os.Remove(manifestPath); err != nil && !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, "fzf-rex: cannot remove native worker manifest")
		return 2
	}
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	var process *childProcess
	var incoming, output *os.File
	status = 2
	message := ""
	defer func() {
		// Repeated terminal-close signals must not interrupt resource cleanup.
		signal.Ignore(syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		process.stop()
		if incoming != nil {
			incoming.Close()
		}
		if output != nil {
			output.Close()
		}
		if !parentAlive(state.Parent) {
			_ = os.RemoveAll(directory)
			return
		}
		if err := atomicJSON(filepath.Join(directory, "result.json"), workerResult{status, message}); err != nil && !os.IsNotExist(err) {
			fmt.Fprintln(os.Stderr, "fzf-rex: could not publish native result")
		}
	}()
	if err := atomicJSON(filepath.Join(directory, "ready.json"), workerIdentity{os.Getenv("REX_BLOCK")}); err != nil {
		return 2
	}
	deadline := time.Now().Add(startTimeout)
	waitFor := func(name string) bool {
		for !exists(filepath.Join(directory, name)) {
			if exists(filepath.Join(directory, "cancel")) || !parentAlive(state.Parent) || time.Now().After(deadline) {
				return false
			}
			select {
			case <-signals:
				return false
			case <-time.After(20 * time.Millisecond):
			}
		}
		return !exists(filepath.Join(directory, "cancel")) && parentAlive(state.Parent)
	}
	if !waitFor("go") {
		return 130
	}
	if state.Piped {
		fd, err := syscall.Open(filepath.Join(directory, "input"), syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if err != nil {
			message = "native input could not open"
			return 2
		}
		incoming = os.NewFile(uintptr(fd), "native-input")
		if !waitFor("input-connected") {
			return 130
		}
		if err := syscall.SetNonblock(fd, false); err != nil {
			message = "native input setup failed"
			return 2
		}
	}
	fd, err := syscall.Open(filepath.Join(directory, "output"), syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		message = "native output has no connected reader"
		return 2
	}
	if err := syscall.SetNonblock(fd, false); err != nil {
		syscall.Close(fd)
		message = "native output setup failed"
		return 2
	}
	output = os.NewFile(uintptr(fd), "native-output")
	args := state.Args
	if state.RawArgs != nil {
		args = nil
		for _, value := range state.RawArgs {
			args = append(args, string(value))
		}
	}
	environment := []string{}
	if state.RawEnv != nil {
		environment = strings.Split(string(state.RawEnv), "\x00")
	} else {
		for key, value := range state.Env {
			environment = append(environment, key+"="+value)
		}
	}
	filtered := make([]string, 0, len(environment)+8)
	for _, value := range environment {
		if !strings.HasPrefix(value, "REX_") && !strings.HasPrefix(value, "FZF_REX_ACTIVE=") {
			filtered = append(filtered, value)
		}
	}
	for _, value := range os.Environ() {
		if strings.HasPrefix(value, "REX_") {
			filtered = append(filtered, value)
		}
	}
	filtered = append(filtered, "FZF_REX_ACTIVE=1")
	cwd := state.Cwd
	if state.RawCwd != nil {
		cwd = string(state.RawCwd)
	}
	cmd := exec.Command(state.Fzf, append(args, "--no-height", "--no-tmux", "--bind=ctrl-z:ignore")...)
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = filtered, cwd, output, os.Stderr
	cmd.Stdin = os.Stdin
	if incoming != nil {
		cmd.Stdin = incoming
	}
	process, err = startChild(cmd)
	if err != nil {
		message = "native fzf could not start: " + err.Error()
		return 2
	}
	if err := touch(filepath.Join(directory, "running")); err != nil {
		message = "could not acknowledge native startup"
		return 2
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-signals:
			return 130
		case <-ticker.C:
			if exists(filepath.Join(directory, "cancel")) || !parentAlive(state.Parent) {
				return 130
			}
		case <-process.done:
			status = process.code
			if status != 0 && status != 1 && status != 130 {
				message = fmt.Sprintf("fzf exited with status %d; use FZF_REX_MODE=inline to inspect its terminal diagnostics", status)
			}
			return status
		}
	}
}

func writeOutput(output *os.File, done chan<- error) {
	buffer := make([]byte, 65536)
	for {
		// On macOS, closing a FIFO's last writer does not reliably wake a
		// kqueue reader. A deadline makes the next read check for EOF again.
		if err := output.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
			done <- err
			return
		}
		n, err := output.Read(buffer)
		if n > 0 {
			if _, writeErr := os.Stdout.Write(buffer[:n]); writeErr != nil {
				done <- writeErr
				return
			}
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		if errors.Is(err, io.EOF) {
			err = nil
			if n == 0 {
				done <- nil
				return
			}
		}
		if err != nil {
			done <- err
			return
		}
	}
}
func streamInput(ctx context.Context, incoming *os.File) {
	defer incoming.Close()
	buffer := make([]byte, 65536)
	for {
		n, err := os.Stdin.Read(buffer)
		if ctx.Err() != nil {
			return
		}
		if n > 0 {
			if _, writeErr := incoming.Write(buffer[:n]); writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func bridge(directory string, output *os.File, watcher *childProcess, piped bool, block string, rex apiCaller, signals <-chan os.Signal) (int, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer output.Close()
	var incoming *os.File
	defer func() {
		if incoming != nil {
			incoming.Close()
		}
	}()
	deadline := time.Now().Add(startTimeout)
	var goneAt time.Time
	running, goSent := false, false
	outputDone := make(chan error, 1)
	var outputResult <-chan error
	outputFinished := false
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var result workerResult
		err := readJSON(filepath.Join(directory, "result.json"), &result)
		haveResult := err == nil
		if err != nil && !os.IsNotExist(err) {
			return 2, fmt.Errorf("invalid native result: %w", err)
		}
		if !running {
			if exists(filepath.Join(directory, "ready.json")) && !goSent {
				var ready workerIdentity
				if err := readJSON(filepath.Join(directory, "ready.json"), &ready); err != nil {
					return 2, err
				}
				if ready.BlockID != block {
					return 2, errors.New("native worker identity did not match the created block")
				}
				if err := touch(filepath.Join(directory, "go")); err != nil {
					return 2, err
				}
				goSent = true
			}
			if piped && incoming == nil && goSent && !haveResult {
				fd, err := syscall.Open(filepath.Join(directory, "input"), syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
				if err == nil {
					incoming = os.NewFile(uintptr(fd), "controller-input")
					if err := touch(filepath.Join(directory, "input-connected")); err != nil {
						return 2, err
					}
				} else if !errors.Is(err, syscall.ENXIO) {
					return 2, err
				}
			}
			running = exists(filepath.Join(directory, "running"))
			if running {
				outputResult = outputDone
				go writeOutput(output, outputDone)
				if piped && incoming != nil {
					go streamInput(ctx, incoming)
				}
			}
			if !running && !haveResult && time.Now().After(deadline) {
				return 2, errors.New("native startup timed out; fzf was not restarted inline")
			}
		}
		if haveResult {
			cancel()
			if incoming != nil {
				incoming.Close()
			}
			if running && !outputFinished {
				select {
				case err := <-outputDone:
					if errors.Is(err, syscall.EPIPE) {
						return 141, nil
					}
					if err != nil {
						return 2, err
					}
				case sig := <-signals:
					return 128 + int(sig.(syscall.Signal)), nil
				case <-time.After(2 * time.Second):
					return 2, errors.New("a background command kept native output open")
				}
			}
			if result.Error != "" {
				fmt.Fprintln(os.Stderr, "fzf-rex: "+result.Error)
			}
			return result.Status, nil
		}
		select {
		case <-watcher.done:
			if goneAt.IsZero() {
				goneAt = time.Now()
			}
			if time.Since(goneAt) > 150*time.Millisecond {
				if watcher.code == 3 {
					var view sessionView
					if err := rex.call("session.view", nil, &view); err != nil {
						return 2, err
					}
					if !resourceAbsent(view, block) {
						return 2, errors.New("could not observe the native Rex terminal")
					}
				}
				if watcher.code == 4 {
					return 2, errors.New("lost the native Rex terminal connection")
				}
				return 130, nil
			}
		default:
		}
		select {
		case sig := <-signals:
			return 128 + int(sig.(syscall.Signal)), nil
		case err := <-outputResult:
			outputResult, outputFinished = nil, true
			if errors.Is(err, syscall.EPIPE) {
				return 141, nil
			}
			if err != nil {
				return 2, err
			}
		case <-ticker.C:
		}
	}
}

func native(rex *rexClient, source blockInfo, mode, fzf string, args []string) (code int, retErr error) {
	directory, err := os.MkdirTemp("", "fzf-rex-")
	if err != nil {
		return 2, err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		os.RemoveAll(directory)
		return 2, err
	}
	label := "fzf-rex-" + hex.EncodeToString(random[:])
	var created createdBlocks
	var watcher *childProcess
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	signal.Ignore(syscall.SIGPIPE) // Report a closed stdout consumer as 141 after cleanup.
	defer signal.Stop(signals)
	defer func() {
		signal.Ignore(syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		_ = touch(filepath.Join(directory, "cancel"))
		cleanupErr := closeOwned(rex, created, label)
		watcher.stop()
		_ = os.RemoveAll(directory)
		if cleanupErr != nil {
			code, retErr = 2, fmt.Errorf("native resource removal could not be verified: %w", cleanupErr)
		}
	}()
	piped := !isTerminal(os.Stdin.Fd())
	if err := syscall.Mkfifo(filepath.Join(directory, "output"), 0600); err != nil {
		return 2, err
	}
	if piped {
		if err := syscall.Mkfifo(filepath.Join(directory, "input"), 0600); err != nil {
			return 2, err
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return 2, err
	}
	state := manifest{Cwd: cwd, RawCwd: []byte(cwd), Fzf: fzf, Piped: piped, Parent: os.Getpid(), RawEnv: []byte(strings.Join(os.Environ(), "\x00"))}
	// A non-nil empty raw-args slice must also survive JSON's omitempty.
	for _, arg := range args {
		state.RawArgs = append(state.RawArgs, []byte(arg))
	}
	if err := atomicJSON(filepath.Join(directory, "manifest.json"), state); err != nil {
		return 2, err
	}
	fd, err := syscall.Open(filepath.Join(directory, "output"), syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return 2, err
	}
	output := os.NewFile(uintptr(fd), "controller-output")
	defer output.Close()
	self, err := os.Executable()
	if err != nil {
		return 2, err
	}
	self, err = filepath.EvalSymlinks(self)
	if err != nil {
		return 2, err
	}
	layout := map[string]any{"block": map[string]any{
		"flavor": "com.superlogical.terminal.shell", "label": label,
		"options": map[string]any{"command": []string{self, "--_worker", directory}, "shell": "none", "cwd": cwd,
			"exit": map[string]any{"on_completion": true, "quick_exit_threshold_ms": 0}},
	}}
	if mode == "pane" {
		size, sizeErr := percentage(envDefault("FZF_REX_PANE_SIZE", "40%"))
		if sizeErr != nil {
			return 2, sizeErr
		}
		if size >= 1 {
			return 2, errors.New("pane size must be less than 100%")
		}
		err = rex.call("session.new_split", map[string]any{"anchor_id": source.BlockID, "direction": "vertical", "side": "after", "ratio": 1 - size, "layout": layout, "focus": true}, &created)
	} else {
		sizes := strings.Split(envDefault("FZF_REX_SIZE", "80%,80%"), ",")
		if len(sizes) == 1 {
			sizes = append(sizes, sizes[0])
		}
		if len(sizes) != 2 {
			return 2, errors.New("FZF_REX_SIZE must be WIDTH%,HEIGHT%")
		}
		width, e1 := percentage(sizes[0])
		height, e2 := percentage(sizes[1])
		if e1 != nil {
			return 2, e1
		}
		if e2 != nil {
			return 2, e2
		}
		err = rex.call("session.new_layer", map[string]any{"window_id": source.WindowID, "layout": layout, "focus": true, "bounds": []float64{(1 - width) / 2, (1 - height) / 2, width, height}}, &created)
	}
	if err != nil {
		return 2, err
	}
	if len(created.BlockIDs) == 0 || created.BlockIDs[0] == "" {
		return 2, errors.New("Rex did not return a native terminal ID")
	}
	cmd := exec.Command(rex.Binary, append(rex.base(), "wait", "-s", rex.Session, created.BlockIDs[0], "--json")...)
	watcher, err = startChild(cmd)
	if err != nil {
		return 2, err
	}
	return bridge(directory, output, watcher, piped, created.BlockIDs[0], rex, signals)
}
