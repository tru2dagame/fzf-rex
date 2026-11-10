package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const version = "0.3.0"

// Embedded so installations need only the standalone executable.
//
//go:embed shell/zsh-integration.zsh
var zshIntegration string

const help = `Usage: fzf-rex [FZF OPTIONS]

fzf-rex is a standalone binary. It needs fzf, plus the Rex CLI for native
layouts; no language runtime is required. All fzf arguments pass through.
--rex-help shows this help; --help and --version belong to fzf.
--rex-zsh prints the optional Zsh widget/completion integration for eval.

Compatibility: -p [WIDTH%[,HEIGHT%]] accepts the fzf-tmux popup-size option.
For example, -p 90% or -p90%,70%. Bare -p means 50%; the last -p wins.
It sizes tmux/Rex popups and is removed for ordinary fzf. Cell sizes are not
supported. -p overrides FZF_REX_SIZE; arguments after -- stay unchanged.

Environment:
  FZF_REX_MODE       auto (default), popup, pane, or inline
  FZF_REX_PREFER     tmux (default) or rex, when MODE is auto
  FZF_REX_SIZE       Popup width,height percentages (default 80%,80%)
  FZF_REX_PANE_SIZE  Temporary split height (default 40%)
  FZF_REX_DEBUG      1 prints backend and fallback reasons to stderr
  FZF_REX_FZF        Override real fzf for native/inline backends
  FZF_REX_REX        Override the Rex CLI executable

Auto: verified tmux popup first; otherwise a Rex popup only for a Mac-only
session on the local Unix server. iOS, unknown clients, and missing context
use the original terminal. Explicit popup/pane bypass the platform check.
A zoomed source uses inline instead of splitting. Noninteractive calls and
nested fzf-rex calls bypass layouts. --rex-version shows the wrapper version.
`

func debug(format string, args ...any) {
	if os.Getenv("FZF_REX_DEBUG") == "1" {
		fmt.Fprintf(os.Stderr, "fzf-rex: "+format+"\n", args...)
	}
}

func executable(name, override string) (string, error) {
	if override != "" {
		name = override
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s executable not found", name)
	}
	return filepath.Abs(path)
}

// This tokenizer only detects noninteractive options. fzf still parses and
// diagnoses the actual options; no shell evaluation takes place here.
func shellWords(value string) []string {
	var words []string
	var word strings.Builder
	var quote rune
	escaped, started := false, false
	for _, r := range value {
		if escaped {
			word.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped, started = true, true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
			continue
		}
		switch r {
		case '\'', '"':
			quote, started = r, true
		case ' ', '\t', '\n', '\r':
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		default:
			started = true
			word.WriteRune(r)
		}
	}
	if quote != 0 || escaped {
		return nil
	}
	if started {
		words = append(words, word.String())
	}
	return words
}

func noninteractive(args []string) bool {
	if os.Getenv("FZF_DEFAULT_OPTS_FILE") != "" {
		return true // Do not open an arbitrary options file just to select a UI.
	}
	for _, arg := range append(shellWords(os.Getenv("FZF_DEFAULT_OPTS")), args...) {
		if arg == "--help" || arg == "--version" || arg == "--man" || arg == "--zsh" || arg == "--bash" || arg == "--fish" || arg == "--filter" || arg == "-f" ||
			strings.HasPrefix(arg, "--filter=") || (strings.HasPrefix(arg, "-f") && len(arg) > 2) {
			return true
		}
	}
	return false
}

func percentage(value string) (float64, error) {
	if !strings.HasSuffix(value, "%") {
		return 0, errors.New("sizes must be percentages, for example 80%")
	}
	n, err := strconv.ParseFloat(strings.TrimSuffix(value, "%"), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 || n > 100 {
		return 0, errors.New("sizes must be greater than 0% and at most 100%")
	}
	return n / 100, nil
}

// Only -p is a wrapper option. These fzf options consume their next argument,
// even when that value looks like a flag (for example, --query -p).
func fzfValueOption(arg string) bool {
	switch arg {
	case "--query", "-q", "--preview", "--bind", "--prompt", "--header", "--footer",
		"--filter", "-f", "--delimiter", "-d", "--nth", "-n", "--with-nth", "--accept-nth",
		"--scheme", "--tail", "--tiebreak", "--style", "--color", "--height", "--min-height",
		"--layout", "--margin", "--padding", "--border-label", "--border-label-pos",
		"--wrap-sign", "--id-nth", "--freeze-left", "--freeze-right", "--scroll-off",
		"--hscroll-off", "--jump-labels", "--gutter", "--gutter-raw", "--pointer", "--marker",
		"--marker-multi-line", "--ellipsis", "--tabstop", "--list-label", "--list-label-pos",
		"--info", "--info-command", "--separator", "--ghost", "--input-label", "--input-label-pos",
		"--preview-window", "--preview-label", "--preview-label-pos", "--preview-wrap-sign",
		"--header-lines", "--header-label", "--header-label-pos", "--footer-label", "--footer-label-pos",
		"--expect", "--with-shell", "--walker", "--walker-root", "--walker-skip", "--history", "--history-size":
		return true
	}
	return false
}

func popupSizeCandidate(arg string) bool {
	if arg == "" {
		return false
	}
	if strings.HasSuffix(arg, "%") {
		return true
	}
	if _, err := strconv.ParseFloat(arg, 64); err == nil {
		return true
	}
	if arg[0] == '+' || arg[0] == '-' {
		arg = arg[1:]
	}
	return len(arg) > 0 && (arg[0] >= '0' && arg[0] <= '9' || arg[0] == '.')
}

func parsePopupArgs(args []string) ([]string, string, error) {
	forwarded := make([]string, 0, len(args))
	size := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			forwarded = append(forwarded, args[i:]...)
			break
		}
		if fzfValueOption(arg) {
			forwarded = append(forwarded, arg)
			if i+1 < len(args) {
				i++
				forwarded = append(forwarded, args[i])
			}
			continue
		}
		if arg != "-p" && !strings.HasPrefix(arg, "-p") {
			forwarded = append(forwarded, arg)
			continue
		}
		value := strings.TrimPrefix(arg, "-p")
		if value == "" {
			value = "50%"
			if i+1 < len(args) && popupSizeCandidate(args[i+1]) {
				i++
				value = args[i]
			}
		}
		parts := strings.Split(value, ",")
		if len(parts) > 2 {
			return nil, "", fmt.Errorf("invalid -p popup size %q: use WIDTH%%[,HEIGHT%%]", value)
		}
		for _, part := range parts {
			if _, err := percentage(part); err != nil {
				return nil, "", fmt.Errorf("invalid -p popup size %q: %w", value, err)
			}
		}
		size = value
	}
	return forwarded, size, nil
}

func envDefault(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

func execProgram(binary string, args []string) int {
	if err := syscall.Exec(binary, append([]string{binary}, args...), os.Environ()); err != nil {
		fmt.Fprintf(os.Stderr, "fzf-rex: %v\n", err)
		return 2
	}
	return 0
}

func tmuxBackend(args []string, popupSize string) (bool, int) {
	pane := os.Getenv("TMUX_PANE")
	if os.Getenv("TMUX") == "" || pane == "" {
		return false, 0
	}
	helper, e1 := exec.LookPath("fzf-tmux")
	multiplexer, e2 := exec.LookPath("tmux")
	if e1 != nil || e2 != nil {
		return false, 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, multiplexer, "display-message", "-p", "-t", pane, "#{pane_id}\t#{version}")
	output, err := cmd.Output()
	fields := strings.Split(strings.TrimSpace(string(output)), "\t")
	if err != nil || len(fields) != 2 || fields[0] != pane {
		return false, 0
	}
	match := regexp.MustCompile(`^(\d+)\.(\d+)`).FindStringSubmatch(fields[1])
	if match == nil {
		return false, 0
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	if major < 3 || (major == 3 && minor < 2) {
		return false, 0
	}
	debug("tmux popup")
	return true, execProgram(helper, append([]string{"-p", popupSize, "--"}, args...))
}

func run(args []string) int {
	if len(args) == 1 && args[0] == "--rex-help" {
		fmt.Print(help)
		return 0
	}
	if len(args) == 1 && args[0] == "--rex-version" {
		fmt.Println("fzf-rex " + version)
		return 0
	}
	if len(args) == 1 && args[0] == "--rex-zsh" {
		fmt.Print(zshIntegration)
		return 0
	}
	if len(args) == 2 && args[0] == "--_worker" {
		return worker(args[1])
	}
	args, explicitSize, err := parsePopupArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fzf-rex: "+err.Error())
		return 2
	}
	popupSize := "80%"
	if explicitSize != "" {
		popupSize = explicitSize
		if err := os.Setenv("FZF_REX_SIZE", explicitSize); err != nil {
			fmt.Fprintln(os.Stderr, "fzf-rex: "+err.Error())
			return 2
		}
	}
	mode, prefer := envDefault("FZF_REX_MODE", "auto"), envDefault("FZF_REX_PREFER", "tmux")
	if mode != "auto" && mode != "popup" && mode != "pane" && mode != "inline" {
		fmt.Fprintln(os.Stderr, "fzf-rex: FZF_REX_MODE must be auto, popup, pane, or inline")
		return 2
	}
	if prefer != "tmux" && prefer != "rex" {
		fmt.Fprintln(os.Stderr, "fzf-rex: FZF_REX_PREFER must be tmux or rex")
		return 2
	}
	fzf, err := executable("fzf", os.Getenv("FZF_REX_FZF"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "fzf-rex: "+err.Error())
		return 2
	}
	self, _ := os.Executable()
	fzfInfo, _ := os.Stat(fzf)
	selfInfo, _ := os.Stat(self)
	if fzfInfo != nil && selfInfo != nil && os.SameFile(fzfInfo, selfInfo) {
		fmt.Fprintln(os.Stderr, "fzf-rex: the real fzf executable resolves to fzf-rex")
		return 2
	}
	inline := func(reason string) int {
		debug("inline: %s", reason)
		return execProgram(fzf, args)
	}
	if mode == "inline" || os.Getenv("FZF_REX_ACTIVE") == "1" || noninteractive(args) {
		return inline("explicit inline, nested invocation, or noninteractive options")
	}
	if mode == "auto" && prefer == "tmux" {
		if used, code := tmuxBackend(args, popupSize); used {
			return code
		}
	}
	rex, source, err := preflight(mode)
	if err != nil {
		if mode == "auto" && prefer == "rex" {
			if used, code := tmuxBackend(args, popupSize); used {
				return code
			}
		}
		return inline(err.Error())
	}
	layout := "popup"
	if mode == "pane" {
		layout = "pane"
	}
	debug("Rex %s", layout)
	code, err := native(rex, source, mode, fzf, args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fzf-rex: %v\n", err)
		return 2
	}
	return code
}

func main() { os.Exit(run(os.Args[1:])) }
