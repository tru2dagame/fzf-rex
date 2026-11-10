package tests

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// These tests exercise the public executable with independent helper processes.
// The helper programs are this test executable under different symlink names;
// neither a running multiplexer nor an interpreter is needed.
var contractBinary string

type contractCall struct {
	Program           string   `json:"program"`
	Args              []string `json:"args"`
	CWD               string   `json:"cwd"`
	DefaultOpts       string   `json:"default_opts"`
	DefaultCommand    string   `json:"default_command"`
	DefaultOptsFile   string   `json:"default_opts_file"`
	CustomEnvironment string   `json:"custom_environment"`
	PopupSize         string   `json:"popup_size"`
}

func TestMain(m *testing.M) {
	if os.Getenv("FZF_REX_TEST_HELPER") == "1" {
		os.Exit(contractHelper())
	}
	if os.Getenv("FZF_REX_INTEGRATION_DRIVER") == "1" {
		os.Exit(integrationDriverMain())
	}
	if os.Getenv("FZF_REX_FZF_TAB_DRIVER") == "1" {
		os.Exit(fzfTabDriverMain())
	}
	if os.Getenv("FZF_REX_ZSH_WIDGET_DRIVER") == "1" {
		os.Exit(zshWidgetDriverMain())
	}
	if installed := os.Getenv("FZF_REX_TEST_BINARY"); installed != "" {
		var err error
		contractBinary, err = filepath.Abs(installed)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		info, err := os.Stat(contractBinary)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
			fmt.Fprintln(os.Stderr, "FZF_REX_TEST_BINARY must name an executable file")
			os.Exit(1)
		}
		os.Exit(m.Run())
	}
	directory, err := os.MkdirTemp("", "fzf-rex-go-tests-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	contractBinary = filepath.Join(directory, "fzf-rex")
	root, err := filepath.Abs("..")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(directory)
		os.Exit(1)
	}
	build := exec.Command("go", "build", "-o", contractBinary, "./cmd/fzf-rex")
	build.Dir = root
	build.Env = contractSetEnv(os.Environ(), map[string]string{
		"GOTOOLCHAIN": "local", "GOPROXY": "off", "CGO_ENABLED": "0",
	})
	if output, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build contract binary: %v\n%s", err, output)
		os.RemoveAll(directory)
		os.Exit(1)
	}
	status := m.Run()
	os.RemoveAll(directory)
	os.Exit(status)
}

func contractHelper() int {
	cwd, _ := os.Getwd()
	call := contractCall{
		Program: filepath.Base(os.Args[0]), Args: os.Args[1:], CWD: cwd,
		DefaultOpts: os.Getenv("FZF_DEFAULT_OPTS"), DefaultCommand: os.Getenv("FZF_DEFAULT_COMMAND"),
		DefaultOptsFile: os.Getenv("FZF_DEFAULT_OPTS_FILE"), CustomEnvironment: os.Getenv("FZF_TEST_CUSTOM"),
		PopupSize: os.Getenv("FZF_REX_SIZE"),
	}
	file, err := os.OpenFile(os.Getenv("FZF_TEST_LOG"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 99
	}
	err = json.NewEncoder(file).Encode(call)
	file.Close()
	if err != nil {
		return 99
	}
	if call.Program == "rex" {
		fmt.Fprintln(os.Stderr, "fake Rex is deliberately unavailable")
		return 4
	}
	if call.Program == "tmux" {
		status, _ := strconv.Atoi(os.Getenv("FZF_TEST_TMUX_STATUS"))
		if status == 0 {
			pane, found := os.LookupEnv("FZF_TEST_TMUX_PANE")
			if !found {
				pane = os.Getenv("TMUX_PANE")
			}
			version, found := os.LookupEnv("FZF_TEST_TMUX_VERSION")
			if !found {
				version = "3.7a"
			}
			fmt.Printf("%s\t%s\n", pane, version)
		}
		return status
	}
	if encoded, found := os.LookupEnv("FZF_TEST_STDOUT"); found {
		value, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return 98
		}
		os.Stdout.Write(value)
	} else {
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			return 97
		}
	}
	if encoded, found := os.LookupEnv("FZF_TEST_STDERR"); found {
		value, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return 98
		}
		os.Stderr.Write(value)
	}
	status, _ := strconv.Atoi(os.Getenv("FZF_TEST_STATUS"))
	return status
}

func contractSetEnv(base []string, values map[string]string) []string {
	result := make([]string, 0, len(base)+len(values))
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if _, replace := values[key]; !replace {
			result = append(result, entry)
		}
	}
	for key, value := range values {
		result = append(result, key+"="+value)
	}
	return result
}

type contractFixture struct {
	t   *testing.T
	dir string
	bin string
	log string
	env []string
}

func newContractFixture(t *testing.T) *contractFixture {
	t.Helper()
	dir := t.TempDir()
	fixture := &contractFixture{t: t, dir: dir, bin: filepath.Join(dir, "bin"), log: filepath.Join(dir, "calls.jsonl")}
	if err := os.Mkdir(fixture.bin, 0700); err != nil {
		t.Fatal(err)
	}
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fzf", "fzf-tmux", "tmux", "rex"} {
		if err := os.Symlink(helper, filepath.Join(fixture.bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(key, "FZF_") && !strings.HasPrefix(key, "REX_") &&
			!strings.HasPrefix(key, "TMUX") && !strings.HasPrefix(key, "ZELLIJ") && key != "PATH" {
			fixture.env = append(fixture.env, entry)
		}
	}
	fixture.env = contractSetEnv(fixture.env, map[string]string{
		"PATH": fixture.bin, "FZF_TEST_LOG": fixture.log, "FZF_REX_TEST_HELPER": "1",
	})
	return fixture
}

type contractResult struct {
	stdout []byte
	stderr []byte
	status int
}

func (f *contractFixture) run(args []string, data []byte, env map[string]string, cwd string, detach bool) contractResult {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, contractBinary, args...)
	command.Env = contractSetEnv(f.env, env)
	command.Dir = cwd
	command.Stdin = bytes.NewReader(data)
	if detach {
		command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	if ctx.Err() != nil {
		f.t.Fatalf("wrapper timed out: %s", stderr.String())
	}
	status := 0
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			status = exit.ExitCode()
		} else {
			f.t.Fatal(err)
		}
	}
	return contractResult{stdout.Bytes(), stderr.Bytes(), status}
}

func (f *contractFixture) calls() []contractCall {
	f.t.Helper()
	data, err := os.ReadFile(f.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var calls []contractCall
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var call contractCall
		if err := decoder.Decode(&call); err == io.EOF {
			break
		} else if err != nil {
			f.t.Fatal(err)
		}
		calls = append(calls, call)
	}
	return calls
}

func (f *contractFixture) assertBackend(program string, args []string, tmuxPreflight bool) contractCall {
	f.t.Helper()
	calls := f.calls()
	var actual []string
	for _, call := range calls {
		actual = append(actual, call.Program)
	}
	expected := []string{program}
	if program == "fzf-tmux" || tmuxPreflight {
		expected = []string{"tmux", program}
	}
	if !reflect.DeepEqual(actual, expected) {
		f.t.Fatalf("backend calls = %v, want %v", actual, expected)
	}
	if len(calls) == 2 {
		preflight := []string{"display-message", "-p", "-t", "%42", "#{pane_id}\t#{version}"}
		if !reflect.DeepEqual(calls[0].Args, preflight) {
			f.t.Fatalf("tmux preflight args = %#v, want %#v", calls[0].Args, preflight)
		}
	}
	last := calls[len(calls)-1]
	if args != nil && !reflect.DeepEqual(last.Args, args) {
		f.t.Fatalf("args = %#v, want %#v", last.Args, args)
	}
	return last
}

func contractExpect(t *testing.T, result contractResult, status int, stdout []byte) {
	t.Helper()
	if result.status != status || !bytes.Equal(result.stdout, stdout) {
		t.Fatalf("status=%d stdout=%q stderr=%q, want status=%d stdout=%q", result.status, result.stdout, result.stderr, status, stdout)
	}
}

func contractTmuxEnv() map[string]string {
	return map[string]string{"TMUX": "/tmp/tmux-fake/default,123,0", "TMUX_PANE": "%42"}
}

func TestContractOutsideRexPreservesArgumentsAndBytes(t *testing.T) {
	f := newContractFixture(t)
	args := []string{"--multi", "--read0", "--print0", "--query=a b'\"$()\\\n末尾", "--preview", "printf '%s\\n' {}"}
	data := []byte("日本語/空 格\x00line\nbreak\x00last\x00")
	result := f.run(args, data, nil, "", false)
	contractExpect(t, result, 0, data)
	if len(result.stderr) != 0 {
		t.Fatalf("unexpected stderr: %q", result.stderr)
	}
	f.assertBackend("fzf", args, false)
}

func TestContractOutputHasNoEncodingOrNewlineChanges(t *testing.T) {
	f := newContractFixture(t)
	data := []byte("query\nenter\n\x00binary\xff\r\nlast\x00\n\n")
	result := f.run([]string{"--print-query", "--expect=enter"}, nil,
		map[string]string{"FZF_TEST_STDOUT": base64.StdEncoding.EncodeToString(data)}, "", false)
	contractExpect(t, result, 0, data)
	f.assertBackend("fzf", nil, false)
}

func TestContractExitStatuses(t *testing.T) {
	for _, status := range []int{0, 1, 2, 126, 127, 130, 199} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			f := newContractFixture(t)
			data := []byte("candidate\n")
			result := f.run(nil, data, map[string]string{"FZF_TEST_STATUS": strconv.Itoa(status)}, "", false)
			contractExpect(t, result, status, data)
			f.assertBackend("fzf", nil, false)
		})
	}
}

func TestContractStderrIsPreserved(t *testing.T) {
	f := newContractFixture(t)
	diagnostic := []byte("fzf: sample diagnostic\n\xff")
	result := f.run(nil, nil, map[string]string{
		"FZF_TEST_STATUS": "2", "FZF_TEST_STDERR": base64.StdEncoding.EncodeToString(diagnostic),
	}, "", false)
	contractExpect(t, result, 2, nil)
	if !bytes.Equal(result.stderr, diagnostic) {
		t.Fatalf("stderr = %q, want %q", result.stderr, diagnostic)
	}
	f.assertBackend("fzf", nil, false)
}

func TestContractWorkingDirectoryAndExportedConfiguration(t *testing.T) {
	f := newContractFixture(t)
	working := filepath.Join(f.dir, "directory with spaces")
	if err := os.Mkdir(working, 0700); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{
		"FZF_DEFAULT_OPTS":    "--no-height --bind 'ctrl-t:toggle-preview'",
		"FZF_DEFAULT_COMMAND": "printf 'one\\ntwo\\n'", "FZF_TEST_CUSTOM": "value with spaces\nand Unicode 界",
	}
	data := []byte("relative/file\n")
	contractExpect(t, f.run(nil, data, values, working, false), 0, data)
	call := f.assertBackend("fzf", nil, false)
	actual, _ := filepath.EvalSymlinks(call.CWD)
	want, _ := filepath.EvalSymlinks(working)
	if actual != want || call.DefaultOpts != values["FZF_DEFAULT_OPTS"] ||
		call.DefaultCommand != values["FZF_DEFAULT_COMMAND"] || call.CustomEnvironment != values["FZF_TEST_CUSTOM"] {
		t.Fatalf("changed caller configuration: %#v", call)
	}
}

func TestContractIncompleteRexContext(t *testing.T) {
	contexts := []map[string]string{
		{"REX_SESSION": "session:missing"}, {"REX_BLOCK": "block:missing"},
		{"REX_SERVER": "unix:///tmp/missing-rex.sock"},
		{"REX_SESSION": "session:missing", "REX_SERVER": "unix:///tmp/missing-rex.sock"},
	}
	for index, env := range contexts {
		t.Run(strconv.Itoa(index), func(t *testing.T) {
			f := newContractFixture(t)
			data := []byte("still present\n")
			contractExpect(t, f.run(nil, data, env, "", false), 0, data)
			f.assertBackend("fzf", nil, false)
		})
	}
}

func TestContractNonlocalEndpointUsesInline(t *testing.T) {
	for _, endpoint := range []string{"http://example.invalid:7297", "remote-host", "tcp://localhost:7297"} {
		t.Run(endpoint, func(t *testing.T) {
			f := newContractFixture(t)
			data := []byte("do not consume before fallback\n")
			env := map[string]string{"REX_SESSION": "session:test", "REX_BLOCK": "block:test", "REX_SERVER": endpoint}
			contractExpect(t, f.run(nil, data, env, "", false), 0, data)
			f.assertBackend("fzf", nil, false)
		})
	}
}

func TestContractInlineAndNestedInvocationBypassLayouts(t *testing.T) {
	for _, preference := range []map[string]string{{"FZF_REX_MODE": "inline"}, {"FZF_REX_ACTIVE": "1"}} {
		f := newContractFixture(t)
		env := contractTmuxEnv()
		for key, value := range preference {
			env[key] = value
		}
		env["REX_SESSION"], env["REX_BLOCK"], env["REX_SERVER"] = "session:test", "block:test", "unix:///tmp/rex-fake.sock"
		data := []byte("input\n")
		contractExpect(t, f.run([]string{"--cycle"}, data, env, "", false), 0, data)
		f.assertBackend("fzf", []string{"--cycle"}, false)
	}
}

func TestContractNoninteractiveArgumentsBypassLayouts(t *testing.T) {
	for _, args := range [][]string{{"--filter", "thing"}, {"--filter=thing"}, {"-f", "thing"}, {"-fthing"}, {"--help"}, {"--version"}, {"--zsh"}, {"--bash"}, {"--fish"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := newContractFixture(t)
			env := contractTmuxEnv()
			env["REX_SESSION"], env["REX_BLOCK"], env["REX_SERVER"] = "session:test", "block:test", "unix:///tmp/rex-fake.sock"
			data := []byte("thing\n")
			contractExpect(t, f.run(args, data, env, "", false), 0, data)
			f.assertBackend("fzf", args, false)
		})
	}
}

func TestContractFilterInDefaultOptionsBypassesLayouts(t *testing.T) {
	for _, options := range []string{"--filter=thing", "--layout=reverse --filter 'thing with spaces'", "-f thing", "-fthing"} {
		t.Run(options, func(t *testing.T) {
			f := newContractFixture(t)
			env := contractTmuxEnv()
			env["FZF_DEFAULT_OPTS"] = options
			data := []byte("thing\x00")
			contractExpect(t, f.run([]string{"--multi"}, data, env, "", false), 0, data)
			if call := f.assertBackend("fzf", []string{"--multi"}, false); call.DefaultOpts != options {
				t.Fatal("default options were changed")
			}
		})
	}
}

func TestContractQuotedFilterTextDoesNotDisableTmux(t *testing.T) {
	f := newContractFixture(t)
	env := contractTmuxEnv()
	env["FZF_DEFAULT_OPTS"] = "--query='literal --filter=x' --bind 'enter:execute(printf --filter=y)'"
	data := []byte("candidate\n")
	contractExpect(t, f.run(nil, data, env, "", false), 0, data)
	f.assertBackend("fzf-tmux", []string{"-p", "80%", "--"}, true)
}

func TestContractOptionsFileIsNotReadByWrapper(t *testing.T) {
	f := newContractFixture(t)
	options := filepath.Join(f.dir, "options.fifo")
	if err := syscall.Mkfifo(options, 0600); err != nil {
		t.Fatal(err)
	}
	env := contractTmuxEnv()
	env["FZF_DEFAULT_OPTS_FILE"] = options
	data := []byte("candidate\n")
	contractExpect(t, f.run([]string{"--cycle"}, data, env, "", false), 0, data)
	if call := f.assertBackend("fzf", []string{"--cycle"}, false); call.DefaultOptsFile != options {
		t.Fatal("options file was changed")
	}
}

func TestContractUnixContextWithoutControllingTTYUsesInline(t *testing.T) {
	f := newContractFixture(t)
	// Darwin Unix socket paths have a small limit; t.TempDir includes the
	// descriptive test name and can exceed it even though ordinary paths work.
	short, err := os.MkdirTemp("", "fzfr-socket-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	socket := filepath.Join(short, "rex.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	env := map[string]string{"REX_SESSION": "session:test", "REX_BLOCK": "block:test", "REX_SERVER": "unix://" + socket}
	data := []byte("not consumed\x00after context check\x00")
	contractExpect(t, f.run([]string{"--multi"}, data, env, "", true), 0, data)
	f.assertBackend("fzf", []string{"--multi"}, false)
}

func TestContractTmuxPriorityAndArguments(t *testing.T) {
	f := newContractFixture(t)
	args := []string{"--cycle", "--multi", "--query=two words"}
	env := contractTmuxEnv()
	env["REX_SESSION"], env["REX_BLOCK"], env["REX_SERVER"] = "session:test", "block:test", "unix:///tmp/rex-fake.sock"
	data := []byte("tmux candidate\n")
	contractExpect(t, f.run(args, data, env, "", false), 0, data)
	f.assertBackend("fzf-tmux", append([]string{"-p", "80%", "--"}, args...), true)
}

func TestContractPopupOptionIsRemovedBeforeInlineFzf(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
		size string
	}{
		{"separate", []string{"--cycle", "-p", "90%", "--multi"}, []string{"--cycle", "--multi"}, "90%"},
		{"attached", []string{"-p88%", "--multi"}, []string{"--multi"}, "88%"},
		{"width-height", []string{"-p90%,70%", "--multi"}, []string{"--multi"}, "90%,70%"},
		{"bare", []string{"-p", "--cycle"}, []string{"--cycle"}, "50%"},
		{"last-wins", []string{"-p", "80%", "--cycle", "-p90%,70%"}, []string{"--cycle"}, "90%,70%"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			f := newContractFixture(t)
			data := []byte("candidate\x00still present\n")
			env := contractTmuxEnv()
			env["FZF_REX_MODE"], env["FZF_REX_SIZE"] = "inline", "65%,60%"
			contractExpect(t, f.run(test.args, data, env, "", false), 0, data)
			call := f.assertBackend("fzf", test.want, false)
			if call.PopupSize != test.size {
				t.Fatalf("effective popup size = %q, want %q", call.PopupSize, test.size)
			}
		})
	}
}

func TestContractPopupOptionIsRemovedBeforeNoninteractiveFzf(t *testing.T) {
	f := newContractFixture(t)
	args := []string{"--cycle", "-p", "90%", "--filter=beta", "--ansi"}
	want := []string{"--cycle", "--filter=beta", "--ansi"}
	data := []byte("alpha\nbeta\n")
	contractExpect(t, f.run(args, data, contractTmuxEnv(), "", false), 0, data)
	f.assertBackend("fzf", want, false)
}

func TestContractPopupOptionControlsTmuxSize(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"separate", []string{"-p", "90%", "--cycle"}, []string{"-p", "90%", "--", "--cycle"}},
		{"attached", []string{"-p88%", "--cycle"}, []string{"-p", "88%", "--", "--cycle"}},
		{"width-height", []string{"-p90%,70%", "--cycle"}, []string{"-p", "90%,70%", "--", "--cycle"}},
		{"bare", []string{"-p", "--cycle"}, []string{"-p", "50%", "--", "--cycle"}},
		{"last-wins", []string{"-p80%", "--cycle", "-p", "90%"}, []string{"-p", "90%", "--", "--cycle"}},
		{"no-p-keeps-default", []string{"--cycle"}, []string{"-p", "80%", "--", "--cycle"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			f := newContractFixture(t)
			env := contractTmuxEnv()
			env["FZF_REX_SIZE"] = "65%,60%"
			data := []byte("candidate\n")
			contractExpect(t, f.run(test.args, data, env, "", false), 0, data)
			f.assertBackend("fzf-tmux", test.want, true)
		})
	}
}

func TestContractPopupTextInFzfValuesIsNotConsumed(t *testing.T) {
	for _, option := range []string{"--query", "-q", "--preview", "--bind", "--prompt", "--header", "--footer",
		"--filter", "-f", "--delimiter", "-d", "--nth", "-n", "--with-nth"} {
		t.Run(option, func(t *testing.T) {
			f := newContractFixture(t)
			args := []string{option, "-p", "--cycle", "--preview=-p90%"}
			data := []byte("candidate\n")
			env := map[string]string{"FZF_REX_MODE": "inline", "FZF_REX_SIZE": "65%"}
			contractExpect(t, f.run(args, data, env, "", false), 0, data)
			if call := f.assertBackend("fzf", args, false); call.PopupSize != "65%" {
				t.Fatalf("fzf value changed popup size: %q", call.PopupSize)
			}
		})
	}
}

func TestContractPopupOptionLeavesOtherFlagsAndEndMarkerAlone(t *testing.T) {
	for _, args := range [][]string{
		{"-d", "|", "-r", "-h", "--cycle"},
		{"--", "-p90%", "--query", "-p"},
		{"--query", "-p90%", "--cycle"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := newContractFixture(t)
			data := []byte("candidate\n")
			contractExpect(t, f.run(args, data, map[string]string{"FZF_REX_MODE": "inline"}, "", false), 0, data)
			f.assertBackend("fzf", args, false)
		})
	}
}

func TestContractInvalidPopupSizeFailsBeforeStartingBackend(t *testing.T) {
	for _, args := range [][]string{
		{"-p", "90"}, {"-p90"}, {"-p", "0%"}, {"-p101%"}, {"-p", "-10%"},
		{"-p90%,"}, {"-p90%,70%,20%"}, {"-pNaN%"}, {"-p=90%"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := newContractFixture(t)
			result := f.run(append(args, "--filter=beta"), []byte("beta\n"), contractTmuxEnv(), "", false)
			if result.status != 2 || !bytes.Contains(result.stderr, []byte("invalid -p popup size")) {
				t.Fatalf("unexpected popup validation: status=%d stderr=%q", result.status, result.stderr)
			}
			if calls := f.calls(); len(calls) != 0 {
				t.Fatalf("invalid size invoked backend: %#v", calls)
			}
		})
	}
}

func TestContractTmuxExitStatus(t *testing.T) {
	f := newContractFixture(t)
	env := contractTmuxEnv()
	env["FZF_TEST_STATUS"] = "130"
	data := []byte("tmux\n")
	contractExpect(t, f.run(nil, data, env, "", false), 130, data)
	f.assertBackend("fzf-tmux", nil, true)
}

func TestContractMissingTmuxProgramsUsesInline(t *testing.T) {
	for _, name := range []string{"tmux", "fzf-tmux"} {
		t.Run(name, func(t *testing.T) {
			f := newContractFixture(t)
			if err := os.Remove(filepath.Join(f.bin, name)); err != nil {
				t.Fatal(err)
			}
			data := []byte("candidate\x00remaining\x00")
			contractExpect(t, f.run([]string{"--cycle"}, data, contractTmuxEnv(), "", false), 0, data)
			f.assertBackend("fzf", []string{"--cycle"}, false)
		})
	}
}

func TestContractStaleTmuxUsesInline(t *testing.T) {
	f := newContractFixture(t)
	env := contractTmuxEnv()
	env["FZF_TEST_TMUX_STATUS"] = "1"
	data := []byte("still available\x00")
	contractExpect(t, f.run([]string{"--multi"}, data, env, "", false), 0, data)
	f.assertBackend("fzf", []string{"--multi"}, true)
}

func TestContractOldOrUnknownTmuxUsesInline(t *testing.T) {
	for _, version := range []string{"3.1c", "2.9", "unknown"} {
		t.Run(version, func(t *testing.T) {
			f := newContractFixture(t)
			env := contractTmuxEnv()
			env["FZF_TEST_TMUX_VERSION"] = version
			data := []byte("old tmux input\n")
			contractExpect(t, f.run(nil, data, env, "", false), 0, data)
			f.assertBackend("fzf", nil, true)
		})
	}
}

func TestContractTmuxPaneMustMatchCaller(t *testing.T) {
	f := newContractFixture(t)
	env := contractTmuxEnv()
	env["FZF_TEST_TMUX_PANE"] = "%99"
	data := []byte("wrong pane input\n")
	contractExpect(t, f.run(nil, data, env, "", false), 0, data)
	f.assertBackend("fzf", nil, true)
}

func TestContractTmuxWithoutPaneUsesInline(t *testing.T) {
	f := newContractFixture(t)
	data := []byte("no pane input\n")
	env := map[string]string{"TMUX": "/tmp/tmux-fake/default,123,0"}
	contractExpect(t, f.run(nil, data, env, "", false), 0, data)
	f.assertBackend("fzf", nil, false)
}

func TestContractFallbackStreamsBeforeInputEOF(t *testing.T) {
	f := newContractFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, contractBinary, "--multi")
	command.Env = f.env
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { command.Process.Kill(); command.Wait() })
	first := []byte("one\x00")
	if _, err := stdin.Write(first); err != nil {
		t.Fatal(err)
	}
	type readResult struct {
		data []byte
		err  error
	}
	ready := make(chan readResult, 1)
	go func() {
		data := make([]byte, len(first))
		_, err := io.ReadFull(stdout, data)
		ready <- readResult{data, err}
	}()
	select {
	case result := <-ready:
		if result.err != nil || !bytes.Equal(result.data, first) {
			t.Fatalf("stream output before EOF: %q, %v", result.data, result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("wrapper waited for input EOF, stderr=%q", stderr.String())
	}
	last := []byte("two\n")
	stdin.Write(last)
	stdin.Close()
	rest, err := io.ReadAll(stdout)
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Wait(); err != nil {
		t.Fatalf("wrapper exit: %v, stderr=%q", err, stderr.String())
	}
	if !bytes.Equal(rest, last) {
		t.Fatalf("remaining stream = %q, want %q", rest, last)
	}
	f.assertBackend("fzf", []string{"--multi"}, false)
}

func TestContractWrapperHelpDoesNotInvokeBackend(t *testing.T) {
	f := newContractFixture(t)
	result := f.run([]string{"--rex-help"}, nil, nil, "", false)
	if result.status != 0 || !bytes.Contains(result.stdout, []byte("FZF_REX_MODE")) ||
		bytes.Contains(bytes.ToLower(result.stdout), []byte("python")) {
		t.Fatalf("unexpected wrapper help: status=%d stdout=%q stderr=%q", result.status, result.stdout, result.stderr)
	}
	if calls := f.calls(); len(calls) != 0 {
		t.Fatalf("help invoked a backend: %#v", calls)
	}
}

func TestContractRealFzfCannotResolveToWrapper(t *testing.T) {
	f := newContractFixture(t)
	result := f.run(nil, nil, map[string]string{"FZF_REX_FZF": contractBinary}, "", false)
	if result.status != 2 || !bytes.Contains(result.stderr, []byte("resolves to fzf-rex")) {
		t.Fatalf("recursion was not diagnosed: status=%d stderr=%q", result.status, result.stderr)
	}
	if calls := f.calls(); len(calls) != 0 {
		t.Fatalf("recursion check invoked a backend: %#v", calls)
	}
}
