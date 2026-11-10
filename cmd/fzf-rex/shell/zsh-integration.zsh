# Source this file after fzf's shell integration. Re-run _fzf_rex_setup if a
# later plugin load replaces __fzfcmd; the existing widget bindings stay intact.
() {
  emulate -L zsh

  _fzf_rex_command() {
    emulate -L zsh
    if (( $+commands[fzf-rex] )) && [[ -x ${commands[fzf-rex]} ]]; then
      command 'fzf-rex' "$@"
    elif [[ -n ${TMUX_PANE-} ]] &&
         { [[ ${FZF_TMUX:-0} != 0 ]] || [[ -n ${FZF_TMUX_OPTS-} ]]; } &&
         (( $+commands[fzf-tmux] )) && [[ -x ${commands[fzf-tmux]} ]]; then
      local -a _fzf_rex_tmux_args
      _fzf_rex_tmux_args=(${(z)${FZF_TMUX_OPTS:--d${FZF_TMUX_HEIGHT:-40%}}})
      command 'fzf-tmux' "${(@Q)_fzf_rex_tmux_args}" -- "$@"
    else
      command 'fzf' "$@"
    fi
  }

  _fzf_rex_histdb_command() {
    # histdb can put --tmux in FZF_DEFAULT_OPTS. The launcher owns the outer
    # layout; disable fzf's nested layout without changing histdb's previews.
    _fzf_rex_command --no-tmux "$@"
  }

  _fzf_rex_setup() {
    emulate -L zsh
    __fzfcmd() {
      builtin print -r -- _fzf_rex_command
    }
    typeset -gx HISTDB_FZF_COMMAND=_fzf_rex_histdb_command
    typeset -g HISTDB_FZF_CMD=_fzf_rex_histdb_command
    builtin zstyle ':fzf-tab:*' fzf-command _fzf_rex_command
  }

  _fzf_rex_setup
}
