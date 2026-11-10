package tests

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type zshIntegrationFixture struct {
	t       *testing.T
	dir     string
	bin     string
	script  string
	env     []string
	program string
	args    string
	opts    string
}

func newZshIntegrationFixture(t *testing.T, programs ...string) *zshIntegrationFixture {
	t.Helper()
	if _, err := exec.LookPath("zsh"); err != nil {
		t.Skip("zsh is required for the shell integration tests")
	}
	script, err := exec.Command(contractBinary, "--rex-zsh").Output()
	if err != nil {
		t.Fatal(err)
	}
	f := &zshIntegrationFixture{t: t, dir: t.TempDir()}
	f.script = filepath.Join(f.dir, "zsh-integration.zsh")
	if err := os.WriteFile(f.script, script, 0600); err != nil {
		t.Fatal(err)
	}
	f.bin = filepath.Join(f.dir, "bin")
	f.program, f.args, f.opts = filepath.Join(f.dir, "program"), filepath.Join(f.dir, "arguments"), filepath.Join(f.dir, "options")
	if err := os.Mkdir(f.bin, 0700); err != nil {
		t.Fatal(err)
	}
	f.env = contractSetEnv(os.Environ(), map[string]string{
		"PATH": f.bin + ":/usr/bin:/bin", "ZDOTDIR": f.dir,
		"TMUX": "", "TMUX_PANE": "", "FZF_TMUX": "", "FZF_TMUX_OPTS": "", "FZF_TMUX_HEIGHT": "",
		"FZF_DEFAULT_OPTS": "--no-height --bind ctrl-r:toggle-raw", "FZF_CTRL_T_OPTS": "--preview 'printf synthetic'",
		"REX_SHELL_TEST_PROGRAM": f.program, "REX_SHELL_TEST_ARGS": f.args, "REX_SHELL_TEST_OPTS": f.opts,
	})
	for _, program := range programs {
		f.addProgram(program)
	}
	return f
}

func (f *zshIntegrationFixture) addProgram(name string) {
	f.t.Helper()
	contents := `#!/bin/sh
printf '%s' "${0##*/}" > "$REX_SHELL_TEST_PROGRAM"
printf '%s\000' "$@" > "$REX_SHELL_TEST_ARGS"
printf '%s' "$FZF_DEFAULT_OPTS" > "$REX_SHELL_TEST_OPTS"
/bin/cat
exit "${REX_SHELL_TEST_STATUS:-0}"
`
	if err := os.WriteFile(filepath.Join(f.bin, name), []byte(contents), 0700); err != nil {
		f.t.Fatal(err)
	}
}

func (f *zshIntegrationFixture) run(body string, input []byte, environment map[string]string, args ...string) ([]byte, []byte, error) {
	f.t.Helper()
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		f.t.Fatal(err)
	}
	command := exec.Command(zsh, append([]string{"-df", "-c", body, "fzf-rex-shell-test", f.script}, args...)...)
	command.Env = contractSetEnv(f.env, environment)
	command.Dir = f.dir
	command.Stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err = command.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func (f *zshIntegrationFixture) assertCall(program string, args []string) {
	f.t.Helper()
	actual, err := os.ReadFile(f.program)
	if err != nil || string(actual) != program {
		f.t.Fatalf("program=%q (%v), want %s", actual, err, program)
	}
	actual, err = os.ReadFile(f.args)
	if err != nil {
		f.t.Fatal(err)
	}
	want := strings.Join(args, "\x00") + "\x00"
	if string(actual) != want {
		f.t.Fatalf("arguments=%q, want %q", actual, want)
	}
}

func TestZshIntegrationSetupIsIdempotentAndPreservesShell(t *testing.T) {
	body := `setopt nounset ksharrays shwordsplit nonomatch
saved_options=$(setopt)
saved_default=$FZF_DEFAULT_OPTS
saved_ctrl_t=$FZF_CTRL_T_OPTS
bindkey -M emacs '^R' beep
bindkey -M emacs '^T' beep
saved_r=$(bindkey -M emacs '^R')
saved_t=$(bindkey -M emacs '^T')
for repeat in 1 2; do
  if [[ $2 == eval ]]; then
    eval "$(<"$1")"
  else
    source "$1"
  fi
done
[[ $saved_options == $(setopt) ]] || exit 21
[[ $saved_default == $FZF_DEFAULT_OPTS && $saved_ctrl_t == $FZF_CTRL_T_OPTS ]] || exit 22
[[ $saved_r == $(bindkey -M emacs '^R') && $saved_t == $(bindkey -M emacs '^T') ]] || exit 23
print -rl -- "$(__fzfcmd)" "$HISTDB_FZF_COMMAND" "$HISTDB_FZF_CMD"
zstyle -s ':fzf-tab:*' fzf-command chosen
print -r -- "$chosen"
`
	for _, method := range []string{"source", "eval"} {
		t.Run(method, func(t *testing.T) {
			f := newZshIntegrationFixture(t)
			stdout, stderr, err := f.run(body, nil, nil, method)
			if err != nil {
				t.Fatalf("shell setup failed: %v: %s", err, stderr)
			}
			want := "_fzf_rex_command\n_fzf_rex_histdb_command\n_fzf_rex_histdb_command\n_fzf_rex_command\n"
			if string(stdout) != want {
				t.Fatalf("setup output=%q, want %q; stderr=%s", stdout, want, stderr)
			}
		})
	}
}

func TestZshIntegrationLauncherPreservesArgumentsBytesAndStatus(t *testing.T) {
	f := newZshIntegrationFixture(t, "fzf-rex", "fzf-tmux", "fzf")
	args := []string{"--query", "-p", "--preview", "printf '%s' synthetic", "--expect=enter,alt-enter", "--read0", "--print0", "", "空 格\nline"}
	input := []byte{'a', 0, 255, '\n', 'b', 0}
	body := `alias fzf='false'
source "$1"
shift
_fzf_rex_command "$@"
`
	stdout, stderr, err := f.run(body, input, map[string]string{"TMUX_PANE": "%42", "FZF_TMUX": "1", "REX_SHELL_TEST_STATUS": "7"}, args...)
	if code := processStatus(err); code != 7 {
		t.Fatalf("status=%d, want 7; stderr=%s", code, stderr)
	}
	if !bytes.Equal(stdout, input) {
		t.Fatalf("stdout=%q, want %q", stdout, input)
	}
	f.assertCall("fzf-rex", args)
}

func TestZshIntegrationHistdbDisablesNestedLayoutWithoutChangingOptions(t *testing.T) {
	f := newZshIntegrationFixture(t, "fzf-rex")
	args := []string{"--query=sample", "--print-query", "--expect=esc,ctrl-r,f1,ctrl-w"}
	options := "--tmux 80% --preview 'source synthetic.zsh; preview {1}'"
	body := `source "$1"
shift
_fzf_rex_histdb_command "$@"
`
	stdout, stderr, err := f.run(body, []byte("sample\n"), map[string]string{"FZF_DEFAULT_OPTS": options}, args...)
	if err != nil || string(stdout) != "sample\n" {
		t.Fatalf("histdb launcher failed: %v, stdout=%q stderr=%s", err, stdout, stderr)
	}
	f.assertCall("fzf-rex", append([]string{"--no-tmux"}, args...))
	preserved, err := os.ReadFile(f.opts)
	if err != nil || string(preserved) != options {
		t.Fatalf("options changed: %q (%v)", preserved, err)
	}
}

func TestZshIntegrationSelectorWorksWithOfficialInvocationPattern(t *testing.T) {
	f := newZshIntegrationFixture(t, "fzf-rex")
	body := `source "$1"
shift
setopt no_aliases
FZF_DEFAULT_OPTS='--scheme=path --multi' FZF_DEFAULT_OPTS_FILE='' $(__fzfcmd) "$@"
`
	args := []string{"--query=synthetic", "--read0", "--print0"}
	input := []byte("synthetic file\x00second\x00")
	stdout, stderr, err := f.run(body, input, nil, args...)
	if err != nil || !bytes.Equal(stdout, input) {
		t.Fatalf("official launch pattern failed: %v stdout=%q stderr=%s", err, stdout, stderr)
	}
	f.assertCall("fzf-rex", args)
	preserved, err := os.ReadFile(f.opts)
	if err != nil || string(preserved) != "--scheme=path --multi" {
		t.Fatalf("per-widget options changed: %q (%v)", preserved, err)
	}
}

func TestZshIntegrationFallbackRouting(t *testing.T) {
	cases := []struct {
		name     string
		programs []string
		env      map[string]string
		program  string
		prefix   []string
	}{
		{"ordinary", []string{"fzf"}, nil, "fzf", nil},
		{"tmux-default-height", []string{"fzf", "fzf-tmux"}, map[string]string{"TMUX_PANE": "%42", "FZF_TMUX": "1"}, "fzf-tmux", []string{"-d40%", "--"}},
		{"tmux-configured-height", []string{"fzf", "fzf-tmux"}, map[string]string{"TMUX_PANE": "%42", "FZF_TMUX": "1", "FZF_TMUX_HEIGHT": "65%"}, "fzf-tmux", []string{"-d65%", "--"}},
		{"tmux-popup-options", []string{"fzf", "fzf-tmux"}, map[string]string{"TMUX_PANE": "%42", "FZF_TMUX": "1", "FZF_TMUX_OPTS": "-p 90%"}, "fzf-tmux", []string{"-p", "90%", "--"}},
		{"tmux-options-enable-layout", []string{"fzf", "fzf-tmux"}, map[string]string{"TMUX_PANE": "%42", "FZF_TMUX": "0", "FZF_TMUX_OPTS": "-p '80%,60%'"}, "fzf-tmux", []string{"-p", "80%,60%", "--"}},
		{"tmux-disabled", []string{"fzf", "fzf-tmux"}, map[string]string{"TMUX_PANE": "%42", "FZF_TMUX": "0"}, "fzf", nil},
		{"no-pane", []string{"fzf", "fzf-tmux"}, map[string]string{"TMUX": "synthetic", "FZF_TMUX": "1"}, "fzf", nil},
		{"missing-tmux-helper", []string{"fzf"}, map[string]string{"TMUX_PANE": "%42", "FZF_TMUX": "1"}, "fzf", nil},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			f := newZshIntegrationFixture(t, test.programs...)
			args := []string{"--query=sample", "--multi"}
			stdout, stderr, err := f.run("source \"$1\"\nshift\n_fzf_rex_command \"$@\"", []byte("sample\n"), test.env, args...)
			if err != nil || string(stdout) != "sample\n" {
				t.Fatalf("fallback failed: %v stdout=%q stderr=%s", err, stdout, stderr)
			}
			f.assertCall(test.program, append(test.prefix, args...))
		})
	}
}

func TestZshIntegrationFallsBackAfterCommandRemovalInSameShell(t *testing.T) {
	f := newZshIntegrationFixture(t, "fzf-rex", "fzf")
	body := `source "$1"
_fzf_rex_command first
command /bin/rm "$2"
_fzf_rex_command second
`
	stdout, stderr, err := f.run(body, nil, nil, filepath.Join(f.bin, "fzf-rex"))
	if err != nil || len(stdout) != 0 {
		t.Fatalf("same-shell fallback failed: %v stdout=%q stderr=%s", err, stdout, stderr)
	}
	f.assertCall("fzf", []string{"second"})
}

func TestZshIntegrationSetupRestoresSelectorAfterLatePluginLoad(t *testing.T) {
	f := newZshIntegrationFixture(t)
	body := `source "$1"
__fzfcmd() { print -r -- fzf; }
HISTDB_FZF_CMD=fzf
zstyle ':fzf-tab:*' fzf-command ftb-tmux-popup
_fzf_rex_setup
print -rl -- "$(__fzfcmd)" "$HISTDB_FZF_CMD"
zstyle -s ':fzf-tab:*' fzf-command chosen
print -r -- "$chosen"
`
	stdout, stderr, err := f.run(body, nil, nil)
	if err != nil {
		t.Fatalf("late setup failed: %v stderr=%s", err, stderr)
	}
	want := "_fzf_rex_command\n_fzf_rex_histdb_command\n_fzf_rex_command\n"
	if string(stdout) != want {
		t.Fatalf("late setup=%q, want %q", stdout, want)
	}
}
