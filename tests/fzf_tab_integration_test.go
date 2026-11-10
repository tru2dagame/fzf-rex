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

// This fixture exercises the installed plugin's picker protocol with synthetic
// completion data. It never loads the user's Zsh config or completion database.
const fzfTabFixtureScript = `
emulate -L zsh -o extended_glob -o no_aliases
zmodload zsh/mapfile
zmodload zsh/terminfo
path=( ${FZF_REX_FZF_TAB_BINARY:h} $path )
eval "$("$FZF_REX_FZF_TAB_BINARY" --rex-zsh)" || exit 91
(( $+functions[_fzf_rex_command] )) || exit 92
typeset -gx FZF_TAB_HOME=$FZF_REX_FZF_TAB_PLUGIN
fpath=( "$FZF_TAB_HOME/lib" $fpath )
autoload -Uz -- -ftb-fzf
function -ftb-zstyle() {
  zstyle $1 ":fzf-tab:$_ftb_curcontext" ${@:2}
}
zstyle ':fzf-tab:*' fzf-command _fzf_rex_command
zstyle ':fzf-tab:*' use-fzf-default-opts no
zstyle ':fzf-tab:*' switch-group F1 F2
zstyle ':fzf-tab:*' fzf-preview 'printf "%s\0%s\0%s\0%s\0%s\0" "$word" "$realpath" "$group" "${words[1]}" "${words[2]}" > "$FZF_REX_FZF_TAB_DIRECTORY/preview-proof"'

function fzf_rex_tab_fixture() {
  local _ftb_curcontext=complete:synthetic-command:argument-1
  local continuous_trigger=/ print_query=alt-enter accept_line=ctrl-o
  local _ftb_query=beta
  local -a words=( synthetic-command 'beta 空格' )
  local -a _ftb_headers=()
  local -a _ftb_groups=( synthetic-alpha-group synthetic-beta-group )
  local bs=$'\2' nul=$'\0'
  local fixture_root="$FZF_REX_FZF_TAB_DIRECTORY/synthetic-root/"
  local -a _ftb_compcap=(
    "alpha${bs}<${nul}>${nul}group${nul}1${nul}realdir${nul}${fixture_root}${nul}word${nul}alpha"
    "beta 空格${bs}<${nul}>${nul}group${nul}2${nul}realdir${nul}${fixture_root}${nul}word${nul}beta 空格"
  )
  -ftb-fzf < "$FZF_REX_FZF_TAB_DIRECTORY/candidates"
}
fzf_rex_tab_fixture
exit $?
`

func fzfTabDriverMain() int {
	if len(os.Args) != 6 || os.Args[1] != "--fzf-tab-driver" {
		fmt.Fprintln(os.Stderr, "invalid fzf-tab integration driver invocation")
		return 99
	}
	mode, directory, binary, plugin := os.Args[2], os.Args[3], os.Args[4], os.Args[5]
	result := integrationResult{}
	zsh, err := exec.LookPath("zsh")
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, zsh, "-f", "-c", fzfTabFixtureScript)
		environment := []string{}
		for _, entry := range os.Environ() {
			if !strings.HasPrefix(entry, "FZF_") {
				environment = append(environment, entry)
			}
		}
		cmd.Env = contractSetEnv(environment, map[string]string{
			"FZF_REX_MODE": "popup", "FZF_REX_DEBUG": "1",
			"FZF_REX_FZF_TAB_BINARY": binary, "FZF_REX_FZF_TAB_PLUGIN": plugin,
			"FZF_REX_FZF_TAB_DIRECTORY": directory,
			"ZDOTDIR":                   directory, "TMPPREFIX": filepath.Join(directory, "zsh"),
			"SHELL": zsh, "TERM": "xterm-256color",
		})
		cmd.Dir, cmd.Stdin = directory, os.Stdin
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err = cmd.Run()
		result.Status, result.Stdout, result.Stderr = processStatus(err), stdout.Bytes(), stderr.String()
		if ctx.Err() != nil {
			result.DriverError = ctx.Err().Error()
		}
	} else {
		result.Status, result.DriverError = 99, err.Error()
	}
	if err := atomicJSON(filepath.Join(directory, "result.json"), result); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 99
	}
	_ = mode // The outer driver chooses confirmation or cancellation.
	return 0
}

func TestFzfTabIntegration(t *testing.T) {
	endpoint, plugin := os.Getenv("FZF_REX_TEST_SERVER"), os.Getenv("FZF_REX_TEST_FZF_TAB")
	if endpoint == "" || plugin == "" {
		t.Skip("set FZF_REX_TEST_SERVER and FZF_REX_TEST_FZF_TAB for synthetic fzf-tab checks")
	}
	if !strings.HasPrefix(endpoint, "unix://") || !filepath.IsAbs(plugin) {
		t.Fatal("an explicit Unix Rex endpoint and absolute fzf-tab plugin path are required")
	}
	for _, name := range []string{"-ftb-fzf", "-ftb-preview.tpl", "ftb-switch-group"} {
		if _, err := os.Stat(filepath.Join(plugin, "lib", name)); err != nil {
			t.Fatal(err)
		}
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
		data, err := cmd.Output()
		if err != nil {
			return data, fmt.Errorf("rex %s: %w: %s", strings.Join(args, " "), err, stderr.String())
		}
		return data, nil
	}
	for _, mode := range []string{"context-reload", "enter", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			directory := t.TempDir()
			if err := os.Mkdir(filepath.Join(directory, "synthetic-root"), 0700); err != nil {
				t.Fatal(err)
			}
			candidates := []byte("\x1b[94m\x00alpha\x00\n\x1b[95m\x00beta 空格\x00\n")
			if err := os.WriteFile(filepath.Join(directory, "candidates"), candidates, 0600); err != nil {
				t.Fatal(err)
			}
			label := fmt.Sprintf("fzf-rex-tab-test-%s-%x", mode, time.Now().UnixNano())
			data, err := command("new", label, "--json", "--shell=none", "--keep-open", "--", "/usr/bin/env",
				"FZF_REX_FZF_TAB_DRIVER=1", helper, "--fzf-tab-driver", mode, directory, contractBinary, plugin)
			if err != nil {
				t.Fatal(err)
			}
			var created struct {
				SessionID      string `json:"session_id"`
				InitialWindows []struct {
					BlockIDs []string `json:"block_ids"`
				} `json:"initial_windows"`
			}
			if err := json.Unmarshal(data, &created); err != nil || created.SessionID == "" {
				t.Fatalf("invalid test session: %s (%v)", data, err)
			}
			session := created.SessionID
			t.Cleanup(func() {
				if _, err := command("kill", session); err != nil {
					t.Errorf("remove fzf-tab test session: %v", err)
				}
			})
			if len(created.InitialWindows) != 1 || len(created.InitialWindows[0].BlockIDs) != 1 {
				t.Fatalf("unexpected source layout: %s", data)
			}
			source := created.InitialWindows[0].BlockIDs[0]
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
				if err := json.Unmarshal(call("session", "inspect", session, "--json"), &value); err != nil {
					t.Fatal(err)
				}
				return value
			}
			proof := []byte("beta 空格\x00" + filepath.Join(directory, "synthetic-root", "beta 空格") +
				"\x00synthetic-beta-group\x00synthetic-command\x00beta 空格\x00")
			deadline := time.Now().Add(25 * time.Second)
			reloadStage, acted := 0, false
			for !exists(filepath.Join(directory, "result.json")) {
				if time.Now().After(deadline) {
					screen, _ := command("capture", "-s", session, "-b", source, "--trim")
					t.Fatalf("fzf-tab timed out; source=%s", screen)
				}
				if !acted {
					for _, window := range view().Windows {
						for _, layer := range window.Layers {
							for _, block := range layer.Blocks {
								if !strings.HasPrefix(block.Label, "fzf-rex-") {
									continue
								}
								actualProof, _ := os.ReadFile(filepath.Join(directory, "preview-proof"))
								if !bytes.Equal(actualProof, proof) {
									continue
								}
								if mode == "cancel" {
									call("send-key", "-s", session, "-b", block.BlockID, "escape")
									acted = true
									continue
								}
								if reloadStage == 0 {
									call("send-key", "-s", session, "-b", block.BlockID, "f2")
									reloadStage = 1
									continue
								}
								groups, _ := filepath.Glob(filepath.Join(directory, "zsh-fzf-tab-*", "current-group.*"))
								if len(groups) != 1 {
									continue
								}
								index, _ := os.ReadFile(groups[0])
								screen, _ := command("capture", "-s", session, "-b", block.BlockID, "--trim")
								if reloadStage == 2 {
									if strings.TrimSpace(string(index)) == "1" && bytes.Contains(screen, []byte("0/1")) {
										call("send-key", "-s", session, "-b", block.BlockID, "f2")
										reloadStage = 3
									}
									continue
								}
								if strings.TrimSpace(string(index)) != "2" || !bytes.Contains(screen, []byte("1/1")) {
									continue
								}
								if reloadStage == 1 {
									call("send-key", "-s", session, "-b", block.BlockID, "f1")
									reloadStage = 2
									continue
								}
								key := "ctrl+o"
								if mode == "enter" {
									key = "enter"
								}
								call("send-key", "-s", session, "-b", block.BlockID, key)
								acted = true
							}
						}
					}
				}
				time.Sleep(40 * time.Millisecond)
			}
			var result integrationResult
			if err := readJSON(filepath.Join(directory, "result.json"), &result); err != nil {
				t.Fatal(err)
			}
			expectedStatus, expected := 0, []byte("beta\nctrl-o\n\x00beta 空格\x00\n")
			if mode == "enter" {
				expected = []byte("beta\n\n\x00beta 空格\x00\n")
			}
			if mode == "cancel" {
				expectedStatus, expected = 130, nil
			}
			if !acted || result.Status != expectedStatus || !bytes.Equal(result.Stdout, expected) || result.DriverError != "" {
				t.Fatalf("fzf-tab result=%+v stdout=%q; expected status=%d stdout=%q acted=%t",
					result, result.Stdout, expectedStatus, expected, acted)
			}
			if !strings.Contains(result.Stderr, "Rex popup") {
				t.Fatalf("fzf-tab did not use a Rex popup: %s", result.Stderr)
			}
			entries, _ := filepath.Glob(filepath.Join(directory, "zsh-fzf-tab-*", "*"))
			if len(entries) != 0 {
				t.Fatalf("fzf-tab metadata was not cleaned: %v", entries)
			}
			remaining := []string{}
			for _, window := range view().Windows {
				for _, layer := range window.Layers {
					for _, block := range layer.Blocks {
						remaining = append(remaining, block.BlockID)
					}
				}
			}
			if len(remaining) != 1 || remaining[0] != source {
				t.Fatalf("native completion pane remained after fzf-tab: %v", remaining)
			}
		})
	}
}
