package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// These tests are opt-in. They create isolated synthetic sessions, never select
// an App window, and close only resources returned for their own sessions.
type integrationResult struct {
	Status      int    `json:"status"`
	Stdout      []byte `json:"stdout"`
	Stderr      string `json:"stderr"`
	DriverError string `json:"driver_error,omitempty"`
}

func integrationDriverMain() int {
	if len(os.Args) != 5 || os.Args[1] != "--driver" {
		fmt.Fprintln(os.Stderr, "invalid integration driver invocation")
		return 99
	}
	name, directory, binary := os.Args[2], os.Args[3], os.Args[4]
	result, err := integrationDriver(name, directory, binary)
	if err != nil {
		result.DriverError = err.Error()
		result.Status = 99
	}
	data, marshalErr := json.Marshal(result)
	if marshalErr != nil {
		fmt.Fprintln(os.Stderr, marshalErr)
		return 99
	}
	path := filepath.Join(directory, "result.json")
	if err := os.WriteFile(path+".new", data, 0600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 99
	}
	if err := os.Rename(path+".new", path); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 99
	}
	return 0
}

func integrationDriver(name, directory, binary string) (integrationResult, error) {
	result := integrationResult{}
	environment := []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "FZF_") {
			environment = append(environment, entry)
		}
	}
	mode := "popup"
	if name == "pane" {
		mode = "pane"
	}
	environment = contractSetEnv(environment, map[string]string{
		"FZF_REX_MODE": mode, "FZF_REX_DEBUG": "1", "TMPDIR": directory,
	})
	arguments := []string{"--no-preview", "--no-mouse", "--query=beta", "--layout=reverse", "--info=inline"}
	switch name {
	case "nul":
		arguments = append(arguments, "--read0", "--print0", "--print-query")
	case "fast":
		arguments = append(arguments, "--select-1")
	case "error":
		arguments = append(arguments, "--this-option-does-not-exist")
	case "multi":
		arguments = append(arguments, "--query=", "--multi", "--bind=load:select-all")
	case "mx-compat":
		arguments = append(arguments, "--cycle", "-p", "90%", "-i", "--ansi",
			"--bind=ctrl-/:toggle-preview", "--preview-window=up:wrap",
			"--preview=printf '%s\\n' synthetic-snippet-preview", "--expect=alt-enter,enter")
	case "popup-size-compat":
		arguments = append(arguments, "-p88%")
	case "become":
		arguments = append(arguments, "--bind=enter:become(printf '%s' become-output)")
	case "callbacks":
		environment = contractSetEnv(environment, map[string]string{"FZF_REX_TEST_TOKEN": "synthetic-token"})
		proof := "printf '%s|%s|%s' \"$PWD\" \"$FZF_REX_TEST_TOKEN\" \"$REX_BLOCK\""
		arguments = append(arguments, "--preview="+proof+" > preview-proof",
			"--bind=start:reload(printf '%s\\n' alpha 'beta 空格')",
			"--bind=enter:execute-silent("+proof+" > execute-proof)+accept")
	case "tty":
		environment = contractSetEnv(environment, map[string]string{
			"FZF_DEFAULT_COMMAND": "printf '%s\\n' alpha 'beta 空格'",
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, arguments...)
	cmd.Env, cmd.Dir = environment, directory
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	var brokenWriter *os.File
	if name == "broken-pipe" {
		reader, writer, err := os.Pipe()
		if err != nil {
			return result, err
		}
		reader.Close()
		brokenWriter = writer
		cmd.Stdout = writer
		defer writer.Close()
	}
	var input io.WriteCloser
	if name == "tty" {
		cmd.Stdin = os.Stdin
	} else {
		var err error
		input, err = cmd.StdinPipe()
		if err != nil {
			return result, err
		}
		defer input.Close()
	}
	if err := cmd.Start(); err != nil {
		return result, err
	}
	if brokenWriter != nil {
		brokenWriter.Close()
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	if err := os.WriteFile(filepath.Join(directory, "controller-pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0600); err != nil {
		return result, err
	}
	if input != nil {
		separator := "\n"
		if name == "nul" {
			separator = "\x00"
		}
		if _, err := io.WriteString(input, "alpha"+separator); err != nil {
			return result, err
		}
		if name == "stream" {
			for !exists(filepath.Join(directory, "feed")) {
				select {
				case <-ctx.Done():
					return result, ctx.Err()
				case <-time.After(20 * time.Millisecond):
				}
			}
		}
		if _, err := io.WriteString(input, "beta 空格"+separator); err != nil {
			return result, err
		}
		input.Close()
	}
	err := cmd.Wait()
	result.Status = processStatus(err)
	result.Stdout, result.Stderr = stdout.Bytes(), stderr.String()
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	return result, nil
}

func TestRexIntegration(t *testing.T) {
	endpoint := os.Getenv("FZF_REX_TEST_SERVER")
	if endpoint == "" {
		t.Skip("set FZF_REX_TEST_SERVER to explicitly test a local Rex Unix server")
	}
	if !strings.HasPrefix(endpoint, "unix://") {
		t.Fatal("integration tests require an explicit local Unix Rex endpoint")
	}
	rex, err := exec.LookPath("rex")
	if err != nil {
		t.Fatal(err)
	}
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := func(args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		base := []string{"--autostart=false", "-S", endpoint, "--timeout", "3s"}
		cmd := exec.CommandContext(ctx, rex, append(base, args...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		output, err := cmd.Output()
		if err != nil {
			return output, fmt.Errorf("rex %s: %w: %s", strings.Join(args, " "), err, stderr.String())
		}
		return output, nil
	}
	cases := []string{"stream", "pane", "nul", "tty", "fast", "error", "escape", "ctrl-c", "close",
		"terminate", "broken-pipe", "kill", "keep-focus", "preserve-pane", "callbacks", "become", "multi", "mx-compat", "popup-size-compat"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			label := fmt.Sprintf("fzf-rex-go-test-%s-%x", name, time.Now().UnixNano())
			output, err := command("new", label, "--json", "--shell=none", "--keep-open", "--", "/usr/bin/env",
				"FZF_REX_INTEGRATION_DRIVER=1", helper, "--driver", name, directory, contractBinary)
			if err != nil {
				t.Fatal(err)
			}
			var created struct {
				SessionID      string `json:"session_id"`
				InitialWindows []struct {
					BlockIDs []string `json:"block_ids"`
				} `json:"initial_windows"`
			}
			if err := json.Unmarshal(output, &created); err != nil || created.SessionID == "" {
				t.Fatalf("invalid created session: %s (%v)", output, err)
			}
			session := created.SessionID
			t.Cleanup(func() {
				if _, err := command("kill", session); err != nil {
					t.Errorf("remove owned test session: %v", err)
				}
			})
			if len(created.InitialWindows) != 1 || len(created.InitialWindows[0].BlockIDs) != 1 {
				t.Fatalf("unexpected initial layout: %s", output)
			}
			initial := created.InitialWindows[0].BlockIDs[0]
			call := func(args ...string) []byte {
				t.Helper()
				value, err := command(args...)
				if err != nil {
					t.Fatal(err)
				}
				return value
			}
			view := func() sessionView {
				t.Helper()
				var value sessionView
				data := call("session", "inspect", session, "--json")
				if err := json.Unmarshal(data, &value); err != nil {
					t.Fatal(err)
				}
				return value
			}
			deadline := time.Now().Add(25 * time.Second)
			acted, streamed := false, false
			kind, extra, nativeBlock := "", "", ""
			var nativeBounds []float64
			for !exists(filepath.Join(directory, "result.json")) {
				if time.Now().After(deadline) {
					screen, _ := command("capture", "-s", session, "-b", initial, "--trim")
					t.Fatalf("timed out; source terminal: %s", screen)
				}
				current := view()
				if !acted {
					for _, window := range current.Windows {
						for _, layer := range window.Layers {
							for _, block := range layer.Blocks {
								if !strings.HasPrefix(block.Label, "fzf-rex-") {
									continue
								}
								kind, nativeBlock = layer.Kind, block.BlockID
								nativeBounds = layer.Bounds
								screen, _ := command("capture", "-s", session, "-b", block.BlockID, "--trim")
								if name == "stream" && !streamed && bytes.Contains(screen, []byte("0/1")) {
									if err := touch(filepath.Join(directory, "feed")); err != nil {
										t.Fatal(err)
									}
									streamed = true
								}
								if !bytes.Contains(screen, []byte("beta 空格")) && name != "close" && name != "terminate" && name != "kill" {
									continue
								}
								if name == "callbacks" {
									proof, _ := os.ReadFile(filepath.Join(directory, "preview-proof"))
									if !strings.HasSuffix(string(proof), "|"+nativeBlock) {
										continue
									}
								}
								if name == "keep-focus" || name == "preserve-pane" {
									var added createdBlocks
									data := call("split", "-s", session, "-b", initial, "--shell=none", "--json", "--", "/bin/cat")
									if err := json.Unmarshal(data, &added); err != nil || len(added.BlockIDs) == 0 {
										t.Fatalf("invalid added pane: %s (%v)", data, err)
									}
									extra = added.BlockIDs[0]
									if name == "preserve-pane" {
										call("move", "-s", session, extra, "right", nativeBlock)
									}
								}
								switch name {
								case "close":
									call("block", "close", "-s", session, nativeBlock)
								case "terminate", "kill":
									data, err := os.ReadFile(filepath.Join(directory, "controller-pid"))
									if err != nil {
										t.Fatal(err)
									}
									pid, err := strconv.Atoi(string(data))
									if err != nil || pid <= 1 {
										t.Fatalf("invalid owned controller PID: %q", data)
									}
									sig := syscall.SIGTERM
									if name == "kill" {
										sig = syscall.SIGKILL
									}
									if err := syscall.Kill(pid, sig); err != nil {
										t.Fatal(err)
									}
								case "fast", "error":
								default:
									key := "enter"
									if name == "escape" {
										key = "escape"
									} else if name == "ctrl-c" {
										key = "ctrl+c"
									}
									call("send-key", "-s", session, "-b", nativeBlock, key)
								}
								acted = true
								break
							}
							if acted {
								break
							}
						}
						if acted {
							break
						}
					}
				}
				time.Sleep(40 * time.Millisecond)
			}
			var result integrationResult
			if err := readJSON(filepath.Join(directory, "result.json"), &result); err != nil {
				t.Fatal(err)
			}
			if result.DriverError != "" {
				t.Fatalf("driver: %s; stderr: %s", result.DriverError, result.Stderr)
			}
			expectedStatus := map[string]int{"error": 2, "escape": 130, "ctrl-c": 130, "close": 130,
				"terminate": 143, "broken-pipe": 141, "kill": 137}[name]
			expected := []byte("beta 空格\n")
			if expectedStatus != 0 {
				expected = nil
			}
			switch name {
			case "nul":
				expected = []byte("beta\x00beta 空格\x00")
			case "become":
				expected = []byte("become-output")
			case "multi":
				expected = []byte("alpha\nbeta 空格\n")
			case "mx-compat":
				expected = []byte("enter\nbeta 空格\n")
			}
			if result.Status != expectedStatus || !bytes.Equal(result.Stdout, expected) {
				t.Fatalf("result: status=%d stdout=%q stderr=%s; expected status=%d stdout=%q", result.Status, result.Stdout,
					result.Stderr, expectedStatus, expected)
			}
			if !strings.Contains(result.Stderr, "Rex ") {
				t.Fatalf("native backend was not selected: %s", result.Stderr)
			}
			if name == "stream" && !streamed {
				t.Fatal("interactive candidates were not observed before producer EOF")
			}
			if name == "pane" && kind != "tiled" {
				t.Fatal("pane backend did not create a tiled split")
			}
			if name == "mx-compat" || name == "popup-size-compat" {
				size := 0.9
				if name == "popup-size-compat" {
					size = 0.88
				}
				expectedBounds := []float64{(1 - size) / 2, (1 - size) / 2, size, size}
				if kind != "floating" || len(nativeBounds) != 4 {
					t.Fatalf("popup layout: kind=%s bounds=%v", kind, nativeBounds)
				}
				for index := range expectedBounds {
					if math.Abs(nativeBounds[index]-expectedBounds[index]) > 1e-6 {
						t.Fatalf("popup bounds=%v, want %v", nativeBounds, expectedBounds)
					}
				}
			}
			if name == "callbacks" {
				resolved, err := filepath.EvalSymlinks(directory)
				if err != nil {
					t.Fatal(err)
				}
				proof := resolved + "|synthetic-token|" + nativeBlock
				for _, name := range []string{"preview-proof", "execute-proof"} {
					data, err := os.ReadFile(filepath.Join(directory, name))
					if err != nil || string(data) != proof {
						t.Fatalf("%s: %q (%v), expected %q", name, data, err, proof)
					}
				}
			}
			deadline = time.Now().Add(3 * time.Second)
			for {
				matches, err := filepath.Glob(filepath.Join(directory, "fzf-rex-*"))
				if err != nil {
					t.Fatal(err)
				}
				if len(matches) == 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("IPC directories were left behind: %v", matches)
				}
				time.Sleep(50 * time.Millisecond)
			}
			current := view()
			remaining := map[string]bool{}
			for _, window := range current.Windows {
				for _, layer := range window.Layers {
					for _, block := range layer.Blocks {
						remaining[block.BlockID] = true
					}
				}
			}
			wantCount := 1
			if extra != "" {
				wantCount++
			}
			if len(remaining) != wantCount || !remaining[initial] || (extra != "" && !remaining[extra]) {
				t.Fatalf("unexpected remaining panes: %v; source=%s extra=%s", remaining, initial, extra)
			}
			wantFocus := initial
			if extra != "" {
				wantFocus = extra
			}
			if name != "preserve-pane" && (len(current.Windows) != 1 || current.Windows[0].FocusedBlockID != wantFocus) {
				t.Fatalf("focus changed unexpectedly: %+v", current.Windows)
			}
		})
	}
}
