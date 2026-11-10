package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestMain dispatches this helper before parsing testing flags. Reusing the Go
// test executable gives the worker a real fzf child without another runtime.
func TestMain(m *testing.M) {
	if os.Getenv("FZF_REX_WORKER_TEST_HELPER") == "1" {
		os.Exit(workerTestHelperMain())
	}
	os.Exit(m.Run())
}

func workerTestHelperMain() int {
	switch os.Getenv("FZF_REX_WORKER_TEST_MODE") {
	case "worker":
		if duration := os.Getenv("FZF_REX_WORKER_TEST_TIMEOUT"); duration != "" {
			value, err := time.ParseDuration(duration)
			if err != nil {
				return 99
			}
			startTimeout = value
		}
		return worker(os.Getenv("FZF_REX_WORKER_TEST_DIRECTORY"))
	case "fzf":
		if err := os.WriteFile(os.Getenv("WORKER_TEST_STARTED"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			return 98
		}
		if path := os.Getenv("WORKER_TEST_CAPTURE_ENV"); path != "" {
			if err := os.WriteFile(path, []byte(os.Getenv("WORKER_TEST_EXPORTED_VALUE")), 0600); err != nil {
				return 95
			}
		}
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			return 97
		}
		value, _ := strconv.Atoi(os.Getenv("WORKER_TEST_STATUS"))
		return value
	case "controller":
		time.Sleep(time.Minute)
		return 0
	default:
		return 96
	}
}

type workerTestProcess struct {
	command *exec.Cmd
	done    chan struct{}
	stdout  bytes.Buffer
	stderr  bytes.Buffer
	err     error
}

func workerTestStart(t *testing.T, environment []string) *workerTestProcess {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := &workerTestProcess{command: exec.Command(executable), done: make(chan struct{})}
	p.command.Env = environment
	p.command.Stdout = &p.stdout
	p.command.Stderr = &p.stderr
	if err := p.command.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		p.err = p.command.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			_ = p.command.Process.Kill()
			select {
			case <-p.done:
			case <-time.After(3 * time.Second):
				t.Error("helper did not stop after SIGKILL")
			}
		}
	})
	return p
}

func (p *workerTestProcess) finished() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *workerTestProcess) status(t *testing.T) int {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not finish within three seconds")
	}
	if p.err == nil {
		return 0
	}
	var exit *exec.ExitError
	if !errors.As(p.err, &exit) {
		t.Fatalf("waiting for worker: %v", p.err)
	}
	return exit.ExitCode()
}

type workerTestFixture struct {
	t         *testing.T
	root      string
	directory string
	started   string
}

func workerTestFixtureFor(t *testing.T) *workerTestFixture {
	t.Helper()
	root := t.TempDir()
	directory := filepath.Join(root, "private")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"input", "output"} {
		if err := syscall.Mkfifo(filepath.Join(directory, name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return &workerTestFixture{t: t, root: root, directory: directory, started: filepath.Join(root, "fzf-started")}
}

func workerTestEnvironment(values map[string]string) []string {
	result := make([]string, 0, len(values))
	for key, value := range values {
		result = append(result, key+"="+value)
	}
	return result
}

func (f *workerTestFixture) start(parent int, piped bool, status int, timeout string, configure ...func(map[string]any)) *workerTestProcess {
	f.t.Helper()
	executable, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	environment := map[string]string{
		"PATH":                       os.Getenv("PATH"),
		"HOME":                       f.root,
		"FZF_REX_WORKER_TEST_HELPER": "1",
		"FZF_REX_WORKER_TEST_MODE":   "fzf",
		"WORKER_TEST_STARTED":        f.started,
		"WORKER_TEST_STATUS":         strconv.Itoa(status),
	}
	manifest := map[string]any{
		"env": environment, "cwd": f.root, "fzf": executable,
		"args": []string{}, "piped": piped, "parent": parent,
	}
	for _, update := range configure {
		update(manifest)
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.directory, "manifest.json"), encoded, 0600); err != nil {
		f.t.Fatal(err)
	}
	environment["FZF_REX_WORKER_TEST_MODE"] = "worker"
	environment["FZF_REX_WORKER_TEST_DIRECTORY"] = f.directory
	environment["FZF_REX_WORKER_TEST_TIMEOUT"] = timeout
	environment["REX_BLOCK"] = "block:worker-test"
	p := workerTestStart(f.t, workerTestEnvironment(environment))
	f.waitFor("ready.json", p)
	if _, err := os.Stat(filepath.Join(f.directory, "manifest.json")); !os.IsNotExist(err) {
		f.t.Fatalf("exported environment manifest remains after READY: %v", err)
	}
	var ready struct {
		BlockID string `json:"block_id"`
	}
	contents, err := os.ReadFile(filepath.Join(f.directory, "ready.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	if err := json.Unmarshal(contents, &ready); err != nil || ready.BlockID != "block:worker-test" {
		f.t.Fatalf("wrong worker identity: %s (%v)", contents, err)
	}
	return p
}

func (f *workerTestFixture) waitFor(name string, process *workerTestProcess) {
	f.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(f.directory, name)); err == nil {
			return
		}
		if process.finished() {
			f.t.Fatalf("worker stopped before %s: status %d, stderr %q", name, process.status(f.t), process.stderr.String())
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("worker did not publish %s", name)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *workerTestFixture) touch(name string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.directory, name), nil, 0600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *workerTestFixture) finish(process *workerTestProcess, expected int, resultExpected bool) map[string]any {
	f.t.Helper()
	if status := process.status(f.t); status != expected {
		f.t.Fatalf("worker status = %d, want %d; stderr: %s", status, expected, process.stderr.String())
	}
	if process.stdout.Len() != 0 {
		f.t.Fatalf("worker protocol leaked terminal stdout: %q", process.stdout.Bytes())
	}
	if !resultExpected {
		if _, err := os.Stat(f.directory); !os.IsNotExist(err) {
			f.t.Fatalf("orphan did not remove private manifest: %v", err)
		}
		return nil
	}
	contents, err := os.ReadFile(filepath.Join(f.directory, "result.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(contents, &result); err != nil {
		f.t.Fatal(err)
	}
	if result["status"] != float64(expected) {
		f.t.Fatalf("result status = %v, want %d", result["status"], expected)
	}
	return result
}

func (f *workerTestFixture) connectInput(process *workerTestProcess) *os.File {
	f.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		descriptor, err := syscall.Open(filepath.Join(f.directory, "input"), syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			file := os.NewFile(uintptr(descriptor), "input")
			f.t.Cleanup(func() { _ = file.Close() })
			return file
		}
		if err != syscall.ENXIO {
			f.t.Fatal(err)
		}
		if process.finished() || time.Now().After(deadline) {
			f.t.Fatal("worker did not open candidate FIFO")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *workerTestFixture) connectOutput() *os.File {
	f.t.Helper()
	descriptor, err := syscall.Open(filepath.Join(f.directory, "output"), syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	file := os.NewFile(uintptr(descriptor), "output")
	f.t.Cleanup(func() { _ = file.Close() })
	return file
}

func (f *workerTestFixture) launch(process *workerTestProcess) (*os.File, *os.File) {
	f.t.Helper()
	output := f.connectOutput()
	f.touch("go")
	incoming := f.connectInput(process)
	f.touch("input-connected")
	f.waitFor("running", process)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(f.started); err == nil {
			break
		}
		if process.finished() || time.Now().After(deadline) {
			f.t.Fatal("fzf child did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return incoming, output
}

func workerTestController(t *testing.T) *workerTestProcess {
	t.Helper()
	return workerTestStart(t, workerTestEnvironment(map[string]string{
		"FZF_REX_WORKER_TEST_HELPER": "1", "FZF_REX_WORKER_TEST_MODE": "controller",
	}))
}

func TestWorkerLifecycle(t *testing.T) {
	t.Run("raw environment survives immediate manifest removal", func(t *testing.T) {
		f := workerTestFixtureFor(t)
		capture := filepath.Join(f.root, "synthetic-environment")
		value := "synthetic-token 日本語 'quoted' \"value\"\n\xff"
		p := f.start(os.Getpid(), true, 7, "", func(state map[string]any) {
			environment := state["env"].(map[string]string)
			environment["WORKER_TEST_CAPTURE_ENV"] = capture
			environment["WORKER_TEST_EXPORTED_VALUE"] = value
			state["raw_env"] = []byte(strings.Join(workerTestEnvironment(environment), "\x00"))
			delete(state, "env")
		})
		if _, err := os.Stat(capture); !os.IsNotExist(err) {
			t.Fatalf("fzf accessed the exported environment before GO: %v", err)
		}
		input, output := f.launch(p)
		payload := []byte("synthetic candidate\x00\xff\n")
		if _, err := input.Write(payload); err != nil {
			t.Fatal(err)
		}
		_ = input.Close()
		f.finish(p, 7, true)
		actual, err := os.ReadFile(capture)
		if err != nil || !bytes.Equal(actual, []byte(value)) {
			t.Fatalf("raw environment changed after manifest removal: %q, %v", actual, err)
		}
		actual, err = io.ReadAll(output)
		if err != nil || !bytes.Equal(actual, payload) {
			t.Fatalf("result bytes changed after manifest removal: %q, %v", actual, err)
		}
	})
	t.Run("cancel before GO never starts fzf", func(t *testing.T) {
		f := workerTestFixtureFor(t)
		p := f.start(os.Getpid(), true, 0, "")
		f.touch("cancel")
		f.finish(p, 130, true)
		if _, err := os.Stat(f.started); !os.IsNotExist(err) {
			t.Fatal("fzf started before GO")
		}
	})
	t.Run("input connection wait is cancellable", func(t *testing.T) {
		f := workerTestFixtureFor(t)
		p := f.start(os.Getpid(), true, 0, "")
		f.touch("go")
		_ = f.connectInput(p)
		f.touch("cancel")
		f.finish(p, 130, true)
		if _, err := os.Stat(f.started); !os.IsNotExist(err) {
			t.Fatal("fzf started before input acknowledgment")
		}
	})
	for _, afterGO := range []bool{false, true} {
		name := "parent death before GO"
		if afterGO {
			name = "parent death after GO without input writer"
		}
		t.Run(name, func(t *testing.T) {
			f := workerTestFixtureFor(t)
			parent := workerTestController(t)
			p := f.start(parent.command.Process.Pid, true, 0, "")
			if afterGO {
				f.touch("go")
			}
			_ = parent.command.Process.Kill()
			_ = parent.status(t)
			f.finish(p, 130, false)
			if _, err := os.Stat(f.started); !os.IsNotExist(err) {
				t.Fatal("fzf started after controller death")
			}
		})
	}
	t.Run("missing result reader cannot block startup", func(t *testing.T) {
		f := workerTestFixtureFor(t)
		p := f.start(os.Getpid(), false, 0, "")
		f.touch("go")
		result := f.finish(p, 2, true)
		if message, _ := result["error"].(string); message == "" {
			t.Fatal("missing output reader did not report an error")
		}
		if _, err := os.Stat(f.started); !os.IsNotExist(err) {
			t.Fatal("fzf started without its result reader")
		}
	})
	for _, afterGO := range []bool{false, true} {
		name := "GO deadline is cancellation"
		if afterGO {
			name = "input handshake deadline never launches fzf"
		}
		t.Run(name, func(t *testing.T) {
			f := workerTestFixtureFor(t)
			p := f.start(os.Getpid(), true, 0, "200ms")
			if afterGO {
				f.touch("go")
			}
			f.finish(p, 130, true)
			if _, err := os.Stat(f.started); !os.IsNotExist(err) {
				t.Fatal("fzf launched after startup deadline")
			}
		})
	}
	for _, signum := range []syscall.Signal{syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT} {
		t.Run("native terminal "+signum.String()+" is cancellation", func(t *testing.T) {
			f := workerTestFixtureFor(t)
			p := f.start(os.Getpid(), true, 0, "")
			if err := p.command.Process.Signal(signum); err != nil {
				t.Fatal(err)
			}
			f.finish(p, 130, true)
		})
	}
	t.Run("controller death stops running child and removes exported data", func(t *testing.T) {
		f := workerTestFixtureFor(t)
		parent := workerTestController(t)
		p := f.start(parent.command.Process.Pid, true, 0, "")
		_, output := f.launch(p)
		contents, err := os.ReadFile(f.started)
		if err != nil {
			t.Fatal(err)
		}
		child, err := strconv.Atoi(string(contents))
		if err != nil {
			t.Fatal(err)
		}
		_ = parent.command.Process.Kill()
		_ = parent.status(t)
		f.finish(p, 130, false)
		if err := syscall.Kill(child, 0); err != syscall.ESRCH {
			t.Fatalf("fzf child survived controller death: %v", err)
		}
		data, err := io.ReadAll(output)
		if err != nil || len(data) != 0 {
			t.Fatalf("result channel did not close: %q, %v", data, err)
		}
	})
	t.Run("binary result and actual exit status survive", func(t *testing.T) {
		f := workerTestFixtureFor(t)
		p := f.start(os.Getpid(), true, 7, "")
		input, output := f.launch(p)
		payload := append([]byte("日本語\x00line\nbreak\x00tail\n\n"), 0xff, 0)
		if _, err := input.Write(payload); err != nil {
			t.Fatal(err)
		}
		_ = input.Close()
		f.finish(p, 7, true)
		actual, err := io.ReadAll(output)
		if err != nil || !bytes.Equal(actual, payload) {
			t.Fatalf("result bytes changed: %q, %v", actual, err)
		}
	})
}

func TestEligibleClientInventory(t *testing.T) {
	cases := []struct {
		name     string
		clients  string
		eligible bool
	}{
		{"one Mac", `[{"info":{"kind":"app","platform":"macos"}}]`, true},
		{"Mac and CLI", `[{"info":{"kind":"app","platform":"macos"}},{"info":{"kind":"cli"}}]`, true},
		{"no viewers", `[]`, false},
		{"CLI alone", `[{"info":{"kind":"cli","platform":"macos"}}]`, false},
		{"iOS only", `[{"info":{"kind":"app","platform":"ios"}}]`, false},
		{"mixed devices", `[{"info":{"kind":"app","platform":"macos"}},{"info":{"kind":"app","platform":"ios"}}]`, false},
		{"unknown viewer kind", `[{"info":{"kind":"app","platform":"macos"}},{"info":{"platform":"macos"}}]`, false},
		{"unknown platform", `[{"info":{"kind":"app","platform":"future"}}]`, false},
		{"unknown state cannot hide iOS", `[{"info":{"kind":"app","platform":"macos"}},{"info":{"kind":"app","platform":"ios"},"connection_state":"future-state"}]`, false},
		{"disconnected iOS is excluded", `[{"info":{"kind":"app","platform":"macos"}},{"info":{"kind":"app","platform":"ios"},"connection_state":"disconnected"}]`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var clients []clientInfo
			if err := json.Unmarshal([]byte(tc.clients), &clients); err != nil {
				t.Fatal(err)
			}
			if actual := eligibleClients(clients); actual != tc.eligible {
				t.Fatalf("eligibleClients = %v, want %v for %s", actual, tc.eligible, tc.clients)
			}
		})
	}
}

type workerTestAPI struct {
	closed     []string
	view       string
	closeError error
	viewError  error
}

func (api *workerTestAPI) call(method string, args map[string]any, result any) error {
	switch method {
	case "session.view":
		if api.viewError != nil {
			return api.viewError
		}
		return json.Unmarshal([]byte(api.view), result)
	case "block.close":
		block, ok := args["block_id"].(string)
		if !ok {
			return errors.New("missing exact block ID")
		}
		api.closed = append(api.closed, block)
		return api.closeError
	default:
		return errors.New("cleanup must not close a whole layer: " + method)
	}
}

func TestOwnedResourceCleanup(t *testing.T) {
	view := `{"windows":[{"layers":[{"blocks":[{"block_id":"block:ours","label":"unique-invocation"},{"block_id":"block:foreign","label":"other-program"}]}]}]}`
	for _, tc := range []struct {
		name    string
		created createdBlocks
	}{
		{"empty response uses nonce", createdBlocks{}},
		{"empty IDs use nonce", createdBlocks{BlockIDs: []string{}}},
		{"empty ID uses nonce", createdBlocks{BlockIDs: []string{""}}},
		{"layer only uses nonce", createdBlocks{LayerID: "layer:ours"}},
		{"known block preserves others in same layer", createdBlocks{BlockIDs: []string{"block:ours"}, LayerID: "layer:ours"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &workerTestAPI{view: view}
			if err := closeOwned(api, tc.created, "unique-invocation"); err != nil {
				t.Fatal(err)
			}
			if len(api.closed) != 1 || api.closed[0] != "block:ours" {
				t.Fatalf("cleanup closed %v; must preserve foreign pane", api.closed)
			}
		})
	}
}

func TestFailedCloseNeedsAbsenceReadback(t *testing.T) {
	for _, tc := range []struct {
		name      string
		view      string
		viewError error
		wantError bool
	}{
		{"already absent", `{"windows":[]}`, nil, false},
		{"still present", `{"windows":[{"layers":[{"blocks":[{"block_id":"block:ours"}]}]}]}`, nil, true},
		{"readback unavailable", "", errors.New("connection lost"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &workerTestAPI{view: tc.view, viewError: tc.viewError, closeError: errors.New("close failed")}
			err := closeOwned(api, createdBlocks{BlockIDs: []string{"block:ours"}}, "unique-invocation")
			if (err != nil) != tc.wantError {
				t.Fatalf("closeOwned error = %v, want error %v", err, tc.wantError)
			}
		})
	}
}

func TestBridgeEarlyClosure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		waitStatus int
		view       string
		viewError  error
		result     *workerResult
		wantStatus int
		wantError  bool
	}{
		{"late wait sees removed block", 3, `{"windows":[]}`, nil, nil, 130, false},
		{"late wait still sees block", 3, `{"windows":[{"layers":[{"blocks":[{"block_id":"block:ours"}]}]}]}`, nil, nil, 2, true},
		{"session vanished during readback", 3, "", errors.New("session missing"), nil, 2, true},
		{"readback connection failed", 3, "", errors.New("connection failed"), nil, 2, true},
		{"wait connection failed", 4, "", nil, nil, 2, true},
		{"actual result wins over late wait", 3, "", nil, &workerResult{Status: 1}, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := t.TempDir()
			path := filepath.Join(directory, "output")
			if err := syscall.Mkfifo(path, 0600); err != nil {
				t.Fatal(err)
			}
			fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				t.Fatal(err)
			}
			output := os.NewFile(uintptr(fd), "output")
			t.Cleanup(func() { _ = output.Close() })
			if tc.result != nil {
				data, err := json.Marshal(tc.result)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(directory, "result.json"), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			watcher := &childProcess{done: make(chan struct{}), code: tc.waitStatus}
			close(watcher.done)
			api := &workerTestAPI{view: tc.view, viewError: tc.viewError}
			status, err := bridge(directory, output, watcher, false, "block:ours", api, make(chan os.Signal))
			if status != tc.wantStatus || (err != nil) != tc.wantError {
				t.Fatalf("bridge = (%d, %v), want (%d, error=%v)", status, err, tc.wantStatus, tc.wantError)
			}
		})
	}
}

// Darwin's kqueue does not reliably wake a FIFO read when its last writer
// closes. This reproduces that transition after output has already arrived;
// simply writing and closing before the reader starts would miss the bug.
func TestOutputCompletesWhenLastFIFOWriterCloses(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "output")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	reader := os.NewFile(uintptr(fd), "controller-output")
	t.Cleanup(func() { _ = reader.Close() })
	fd, err = syscall.Open(path, syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	writer := os.NewFile(uintptr(fd), "native-output")
	t.Cleanup(func() { _ = writer.Close() })
	result, err := os.CreateTemp(directory, "stdout-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = result.Close() })
	originalStdout := os.Stdout
	os.Stdout = result
	t.Cleanup(func() { os.Stdout = originalStdout })
	done := make(chan error, 1)
	go writeOutput(reader, done)
	payload := []byte("beta 空格\x00\xff\n\n")
	if _, err := writer.Write(payload); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		info, err := result.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() == int64(len(payload)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("result bytes did not reach stdout while writer remained open")
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		_ = reader.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		t.Fatal("output copy did not observe last-writer closure within one second")
	}
	actual, err := os.ReadFile(result.Name())
	if err != nil || !bytes.Equal(actual, payload) {
		t.Fatalf("result bytes changed: %q, %v", actual, err)
	}
}
