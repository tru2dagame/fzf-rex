package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This driver loads the installed widget definitions, but uses a private
// ZDOTDIR, synthetic history and a new fixture database. Selected commands are
// returned as text only; nothing accepts or executes the shell's BUFFER.
func zshWidgetDriverMain() int {
	if len(os.Args) != 7 || os.Args[1] != "--driver" {
		return 99
	}
	name, dir, binary, shell, plugin := os.Args[2], os.Args[3], os.Args[4], os.Args[5], os.Args[6]
	result, err := zshWidgetDriver(name, dir, binary, shell, plugin)
	if err != nil {
		result.DriverError, result.Status = err.Error(), 99
	}
	if err := atomicJSON(filepath.Join(dir, "result.json"), result); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 99
	}
	return 0
}

func zshWidgetDriver(name, dir, binary, shell, plugin string) (integrationResult, error) {
	result := integrationResult{}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		return result, err
	}
	if err := os.Symlink(binary, filepath.Join(bin, "fzf-rex")); err != nil {
		return result, err
	}
	for _, name := range []string{"alpha", "beta 空格", "history", ".zshenv"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			return result, err
		}
	}
	database := filepath.Join(dir, "history.db")
	sqlite := exec.Command("sqlite3", database, `
CREATE TABLE commands(id INTEGER PRIMARY KEY, argv TEXT);
CREATE TABLE places(id INTEGER PRIMARY KEY, host TEXT, dir TEXT);
CREATE TABLE history(id INTEGER PRIMARY KEY, command_id INTEGER, place_id INTEGER,
 start_time INTEGER, exit_status INTEGER, duration REAL, session INTEGER);
INSERT INTO commands VALUES(1,'printf synthetic-alpha'),(2,'printf synthetic-beta 空格');
INSERT INTO places VALUES(1,'synthetic-host','/synthetic-directory');
INSERT INTO history VALUES(1,1,1,1700000000,0,1,1),(2,2,1,1700000001,0,2,1);
`)
	if output, err := sqlite.CombinedOutput(); err != nil {
		return result, fmt.Errorf("fixture database: %w: %s", err, output)
	}
	preview := `source "$FZF_REX_WIDGET_PLUGIN"
functions -c histdb-detail _fzf_rex_test_histdb_detail
histdb-detail() {
  print -rn -- "$1|$2" > "$FZF_REX_WIDGET_DIRECTORY/preview-proof"
  _fzf_rex_test_histdb_detail "$@"
}
`
	if err := os.WriteFile(filepath.Join(dir, "preview.zsh"), []byte(preview), 0600); err != nil {
		return result, err
	}
	script := `
HISTFILE="$FZF_REX_WIDGET_DIRECTORY/history"
SAVEHIST=0
HISTSIZE=20
fc -p "$HISTFILE" 20 0
source "$FZF_REX_WIDGET_SHELL"
zle() {
  case "$1" in reset-prompt|redisplay) return 0;; *) builtin zle "$@";; esac
}
eval "$(command fzf-rex --rex-zsh)"
case "$FZF_REX_WIDGET_CASE" in
  file)
    export FZF_CTRL_T_COMMAND="printf '%s\n' alpha 'beta 空格'"
    export FZF_CTRL_T_OPTS="--query=beta --no-preview"
    LBUFFER='selected '
    fzf-file-widget
    print -rn -- "$LBUFFER"
    ;;
  history)
    print -s -- 'printf synthetic-alpha'
    print -s -- 'printf synthetic-beta 空格'
    # Zsh exposes print -s's last event to $history after the next insertion.
    print -s -- 'printf synthetic-sentinel'
    LBUFFER='synthetic-beta'
    BUFFER=''
    fzf-history-widget
    print -rn -- "$BUFFER"
    ;;
  histdb|histdb-cancel)
    source "$FZF_REX_WIDGET_PLUGIN"
    FZF_HISTDB_FILE="$FZF_REX_WIDGET_DIRECTORY/preview.zsh"
    histdb-fzf-query() {
      print -r -- '1 01/01 00:00 0 1 printf synthetic-alpha'
      print -r -- '2 01/01 00:01 0 2 printf synthetic-beta 空格'
    }
    BUFFER='synthetic-beta'
    histdb-fzf-widget
    print -rn -- "$BUFFER"
    ;;
esac
`
	environment := []string{}
	for _, value := range os.Environ() {
		key := strings.SplitN(value, "=", 2)[0]
		if strings.HasPrefix(key, "FZF_") || strings.HasPrefix(key, "HISTDB_") || key == "HISTFILE" || key == "TRU_HISTFILE" {
			continue
		}
		environment = append(environment, value)
	}
	environment = contractSetEnv(environment, map[string]string{
		"PATH":    bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"ZDOTDIR": dir, "HISTFILE": filepath.Join(dir, "history"), "TRU_HISTFILE": filepath.Join(dir, "history"),
		"HISTDB_FILE": database, "HISTDB_SESSION": "1", "HISTDB_FZF_DEFAULT_MODE": "4",
		"HISTDB_FZF_FORCE_DATE_FORMAT": "us", "HISTDB_FZF_LOGFILE": "",
		"FZF_REX_MODE": "popup", "FZF_REX_DEBUG": "1", "FZF_DEFAULT_OPTS": "--layout=reverse --info=inline --no-color",
		"TMUX": "", "TMUX_PANE": "", "TMPDIR": dir, "SHELL": "/bin/zsh",
		"FZF_REX_WIDGET_CASE": name, "FZF_REX_WIDGET_DIRECTORY": dir,
		"FZF_REX_WIDGET_SHELL": shell, "FZF_REX_WIDGET_PLUGIN": plugin,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "zsh", "-dfi", "-c", script)
	cmd.Env, cmd.Dir, cmd.Stdin = environment, dir, os.Stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	result.Status, result.Stdout, result.Stderr = processStatus(err), stdout.Bytes(), stderr.String()
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	return result, nil
}

func TestZshWidgetIntegration(t *testing.T) {
	endpoint, plugin := os.Getenv("FZF_REX_TEST_SERVER"), os.Getenv("FZF_REX_TEST_HISTDB_PLUGIN")
	if endpoint == "" || plugin == "" {
		t.Skip("set FZF_REX_TEST_SERVER and FZF_REX_TEST_HISTDB_PLUGIN for isolated widget integration")
	}
	if !strings.HasPrefix(endpoint, "unix://") {
		t.Fatal("widget integration requires an explicit local Unix server")
	}
	for _, program := range []string{"rex", "zsh", "sqlite3"} {
		if _, err := exec.LookPath(program); err != nil {
			t.Skipf("%s is needed for the widget fixture", program)
		}
	}
	shell := os.Getenv("FZF_REX_TEST_FZF_SHELL")
	if shell == "" {
		fzf, err := exec.LookPath("fzf")
		if err != nil {
			t.Fatal(err)
		}
		fzf, err = filepath.EvalSymlinks(fzf)
		if err != nil {
			t.Fatal(err)
		}
		shell = filepath.Join(filepath.Dir(filepath.Dir(fzf)), "shell", "key-bindings.zsh")
	}
	for _, path := range []string{shell, plugin} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := func(args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "rex", append([]string{"--autostart=false", "-S", endpoint, "--timeout", "3s"}, args...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		output, err := cmd.Output()
		if err != nil {
			return output, fmt.Errorf("rex %v: %w: %s", args, err, stderr.String())
		}
		return output, nil
	}
	for _, name := range []string{"file", "history", "histdb", "histdb-cancel"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			data, err := command("new", "fzf-rex-widget-test-"+name, "--json", "--shell=none", "--keep-open", "--",
				"/usr/bin/env", "FZF_REX_ZSH_WIDGET_DRIVER=1", helper, "--driver", name, dir, contractBinary, shell, plugin)
			if err != nil {
				t.Fatal(err)
			}
			var created struct {
				SessionID      string `json:"session_id"`
				InitialWindows []struct {
					BlockIDs []string `json:"block_ids"`
				} `json:"initial_windows"`
			}
			if err := json.Unmarshal(data, &created); err != nil || created.SessionID == "" || len(created.InitialWindows) != 1 {
				t.Fatalf("invalid source session: %s (%v)", data, err)
			}
			session, initial := created.SessionID, created.InitialWindows[0].BlockIDs[0]
			t.Cleanup(func() {
				if _, err := command("kill", session); err != nil {
					t.Error(err)
				}
			})
			readView := func() sessionView {
				t.Helper()
				data, err := command("session", "inspect", session, "--json")
				if err != nil {
					t.Fatal(err)
				}
				var view sessionView
				if err := json.Unmarshal(data, &view); err != nil {
					t.Fatal(err)
				}
				return view
			}
			deadline, acted := time.Now().Add(25*time.Second), false
			for !exists(filepath.Join(dir, "result.json")) {
				if time.Now().After(deadline) {
					screen, _ := command("capture", "-s", session, "-b", initial, "--trim")
					t.Fatalf("widget timed out: %s", screen)
				}
				if !acted {
					for _, window := range readView().Windows {
						for _, layer := range window.Layers {
							for _, block := range layer.Blocks {
								if !strings.HasPrefix(block.Label, "fzf-rex-") {
									continue
								}
								screen, _ := command("capture", "-s", session, "-b", block.BlockID, "--trim")
								if !bytes.Contains(screen, []byte("beta 空格")) {
									continue
								}
								if name == "histdb" || name == "histdb-cancel" {
									proof, _ := os.ReadFile(filepath.Join(dir, "preview-proof"))
									if !strings.HasSuffix(string(proof), "history.db|2") {
										continue
									}
								}
								key := "enter"
								if name == "histdb-cancel" {
									key = "escape"
								}
								if _, err := command("send-key", "-s", session, "-b", block.BlockID, key); err != nil {
									t.Fatal(err)
								}
								acted = true
							}
						}
					}
				}
				time.Sleep(40 * time.Millisecond)
			}
			var result integrationResult
			if err := readJSON(filepath.Join(dir, "result.json"), &result); err != nil {
				t.Fatal(err)
			}
			if result.DriverError != "" || result.Status != 0 {
				t.Fatalf("driver result: %#v", result)
			}
			want := "printf synthetic-beta 空格"
			if name == "file" {
				want = "selected beta\\ 空格 "
			}
			if name == "histdb-cancel" {
				want = "synthetic-beta"
			}
			if string(result.Stdout) != want {
				t.Fatalf("widget output %q, want %q; stderr=%s", result.Stdout, want, result.Stderr)
			}
			if !acted || !strings.Contains(result.Stderr, "Rex popup") {
				t.Fatalf("native popup was not used: %s", result.Stderr)
			}
			view := readView()
			if len(view.Windows) != 1 || view.Windows[0].FocusedBlockID != initial {
				t.Fatalf("source focus changed: %#v", view)
			}
			remaining := []string{}
			for _, window := range view.Windows {
				for _, layer := range window.Layers {
					for _, block := range layer.Blocks {
						remaining = append(remaining, block.BlockID)
					}
				}
			}
			if len(remaining) != 1 || remaining[0] != initial {
				t.Fatalf("owned popup not removed: %v", remaining)
			}
		})
	}
}
