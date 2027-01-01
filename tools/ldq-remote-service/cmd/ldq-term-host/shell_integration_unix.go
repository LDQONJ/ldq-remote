//go:build linux || darwin

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func chownPathIfRoot(path string, uid, gid int) {
	if os.Geteuid() != 0 || uid <= 0 || path == "" {
		return
	}
	_ = os.Chown(path, uid, gid)
}

func upsertEnv(env []string, key, val string) []string {
	prefix := key + "="
	for i, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			env[i] = prefix + val
			return env
		}
	}
	return append(env, prefix+val)
}

func getEnvVal(env []string, key string) (string, bool) {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return kv[len(prefix):], true
		}
	}
	return "", false
}

const bashIntegrationBody = `if [ "${LDQ_SHELL_LOGIN:-}" = "1" ]; then
  unset LDQ_SHELL_LOGIN
  [ -r /etc/profile ] && . /etc/profile
  if [ -r "$HOME/.bash_profile" ]; then
    . "$HOME/.bash_profile"
  elif [ -r "$HOME/.bash_login" ]; then
    . "$HOME/.bash_login"
  elif [ -r "$HOME/.profile" ]; then
    . "$HOME/.profile"
  elif [ -r "$HOME/.bashrc" ]; then
    . "$HOME/.bashrc"
  fi
else
  unset LDQ_SHELL_LOGIN
  [ -r /etc/bash.bashrc ] && . /etc/bash.bashrc
  [ -r "$HOME/.bashrc" ] && . "$HOME/.bashrc"
fi

# Auto-yield if user already runs ble.sh inline suggestions
if [ -n "${BLE_VERSION:-}" ]; then
  printf '\033]133;P;ldq_autosuggest=0\033\\'
  return 0 2>/dev/null || true
fi

__ldq_cur_uid="${EUID:-$(id -u 2>/dev/null || echo 0)}"
__ldq_prompt_seen=0
__ldq_in_preexec=0

__ldq_seed_subshell_history() {
  [ "$__ldq_cur_uid" = "$__ldq_owner_uid" ] && return 0
  local __hf="${HISTFILE:-$HOME/.bash_history}"
  [ -r "$__hf" ] || return 0
  command -v base64 >/dev/null 2>&1 || return 0
  local __b64
  __b64="$(tail -n 500 "$__hf" 2>/dev/null | tail -c 49152 | base64 2>/dev/null | tr -d '\r\n')"
  [ -n "$__b64" ] && printf '\033]7772;seed;bash;%s;%s\033\\' "$__ldq_cur_uid" "$__b64"
}
__ldq_seed_subshell_history

__ldq_wrap_ps1() {
  local __ldq_rc=$?
  case "${PS1:-}" in
    *$'\033]133;B'*) ;;
    *)
      PS1=$'\001\033]133;A\033\\\002'"${PS1:-}"$'\001\033]133;B\033\\\002'
      ;;
  esac
  return "$__ldq_rc"
}

__ldq_precmd() {
  local __ldq_rc=$?
  if [ "$__ldq_prompt_seen" = "1" ]; then
    printf '\033]133;D;%s\033\\' "$__ldq_rc"
  fi
  printf '\033]133;P;ldq_uid=%s\033\\' "$__ldq_cur_uid"
  __ldq_prompt_seen=1
  __ldq_in_preexec=0
  __ldq_wrap_ps1
  return "$__ldq_rc"
}

if [ "${BASH_VERSINFO[0]:-0}" -gt 4 ] || { [ "${BASH_VERSINFO[0]:-0}" -eq 4 ] && [ "${BASH_VERSINFO[1]:-0}" -ge 4 ]; }; then
  case "${PS0:-}" in
    *$'\033]133;C'*) ;;
    *) PS0="${PS0:-}"$'\033]133;C\033\\' ;;
  esac
else
  __ldq_preexec() {
    [ -n "${COMP_LINE:-}" ] && return
    [ "$__ldq_in_preexec" = "1" ] && return
    case "${BASH_COMMAND:-}" in
      __ldq_precmd*|__ldq_wrap_ps1*) return ;;
    esac
    __ldq_in_preexec=1
    printf '\033]133;C\033\\'
  }
  if [ -z "$(trap -p DEBUG 2>/dev/null || true)" ]; then
    trap '__ldq_preexec' DEBUG
  fi
fi

if [[ "$(declare -p PROMPT_COMMAND 2>/dev/null)" == "declare -a"* ]]; then
  PROMPT_COMMAND=("__ldq_precmd" "${PROMPT_COMMAND[@]}" "__ldq_wrap_ps1")
elif [ -n "${PROMPT_COMMAND:-}" ]; then
  PROMPT_COMMAND="__ldq_precmd; ${PROMPT_COMMAND}; __ldq_wrap_ps1"
else
  PROMPT_COMMAND="__ldq_precmd"
fi

# Propagate ldq shell integration into interactive sudo shells (sudo -i / sudo -s / sudo bash / sudo zsh)
if ! declare -F sudo >/dev/null 2>&1 && ! alias sudo >/dev/null 2>&1; then
  __ldq_lookup_user_shell() {
    local __u="$1" __s=""
    if command -v getent >/dev/null 2>&1; then
      __s="$(getent passwd "$__u" 2>/dev/null | cut -d: -f7)"
    elif command -v dscl >/dev/null 2>&1; then
      __s="$(dscl . -read "/Users/$__u" UserShell 2>/dev/null | awk '{print $2}')"
    elif [ -r /etc/passwd ]; then
      __s="$(awk -F: -v u="$__u" '$1 == u { print $7; exit }' /etc/passwd 2>/dev/null)"
    fi
    printf '%s' "${__s:-${SHELL:-/bin/bash}}"
  }

  __ldq_can_read_wrapper() {
    local __u="$1" __p="$2" __cur_u __cur_id
    [ -r "$__p" ] || return 1
    case "$__u" in
      root|0|\#0) return 0 ;;
    esac
    __cur_u="$(id -un 2>/dev/null || printf '%s' "${USER:-}")"
    __cur_id="$(id -u 2>/dev/null || printf '')"
    if [ -n "$__cur_u" ] && [ "$__u" = "$__cur_u" ]; then return 0; fi
    if [ -n "$__cur_id" ] && { [ "$__u" = "$__cur_id" ] || [ "$__u" = "#$__cur_id" ]; }; then return 0; fi
    return 1
  }

  sudo() {
    if [ ! -t 0 ] || [ ! -t 1 ] || [ "$#" -eq 0 ]; then
      command sudo "$@"
      return $?
    fi
    local __want_i=0 __want_s=0 __want_E=0 __target_user="root" __saw_unknown=0
    local -a __flags=() __flags_no_s=() __rest=()
    local __arg="" __i=1 __n="$#"
    while [ "$__i" -le "$__n" ]; do
      __arg="${!__i}"
      case "$__arg" in
        --)
          __i=$((__i + 1))
          while [ "$__i" -le "$__n" ]; do
            __rest+=("${!__i}")
            __i=$((__i + 1))
          done
          break
          ;;
        -i)
          __want_i=1
          __flags+=("$__arg")
          __flags_no_s+=("$__arg")
          ;;
        -s)
          __want_s=1
          __flags+=("$__arg")
          ;;
        -E)
          __want_E=1
          __flags+=("$__arg")
          __flags_no_s+=("$__arg")
          ;;
        -H|-P|-n|-A|-k)
          __flags+=("$__arg")
          __flags_no_s+=("$__arg")
          ;;
        -u)
          __flags+=("$__arg")
          __flags_no_s+=("$__arg")
          __i=$((__i + 1))
          if [ "$__i" -le "$__n" ]; then
            __target_user="${!__i}"
            __flags+=("${!__i}")
            __flags_no_s+=("${!__i}")
          else
            __saw_unknown=1
            break
          fi
          ;;
        -g|-p)
          __flags+=("$__arg")
          __flags_no_s+=("$__arg")
          __i=$((__i + 1))
          if [ "$__i" -le "$__n" ]; then
            __flags+=("${!__i}")
            __flags_no_s+=("${!__i}")
          else
            __saw_unknown=1
            break
          fi
          ;;
        -*)
          __saw_unknown=1
          break
          ;;
        *)
          while [ "$__i" -le "$__n" ]; do
            __rest+=("${!__i}")
            __i=$((__i + 1))
          done
          break
          ;;
      esac
      __i=$((__i + 1))
    done

    if [ "$__saw_unknown" -eq 1 ]; then
      command sudo "$@"
      return $?
    fi

    local -a __zenv=(LDQ_ZDOTDIR="$__ldq_zdotdir" ZDOTDIR="$__ldq_zdotdir")
    if [ "$__want_i" -eq 0 ] && { [ "$__want_E" -eq 1 ] || [ "$__target_user" = "$(id -un 2>/dev/null || printf '%s' "${USER:-}")" ]; }; then
      local __zorig=""
      if [ -n "${LDQ_ORIG_ZDOTDIR:-}" ]; then
        __zorig="$LDQ_ORIG_ZDOTDIR"
      elif [ -n "${ZDOTDIR:-}" ] && [ "$ZDOTDIR" != "$__ldq_zdotdir" ]; then
        __zorig="$ZDOTDIR"
      fi
      if [ -n "$__zorig" ]; then
        __zenv+=("LDQ_ORIG_ZDOTDIR=$__zorig")
      fi
    fi

    if [ "$__want_i" -eq 1 ] && [ "${#__rest[@]}" -eq 0 ]; then
      local __sh
      __sh="$(__ldq_lookup_user_shell "$__target_user")"
      case "${__sh##*/}" in
        bash)
          if __ldq_can_read_wrapper "$__target_user" "$__ldq_bash_rc"; then
            command sudo "${__flags[@]}" env LDQ_SHELL_LOGIN=1 "$__sh" --rcfile "$__ldq_bash_rc" -i
            return $?
          fi
          ;;
        zsh)
          if [ -d "$__ldq_zdotdir" ] && __ldq_can_read_wrapper "$__target_user" "$__ldq_zdotdir"; then
            command sudo "${__flags[@]}" env "${__zenv[@]}" "$__sh" -l
            return $?
          fi
          ;;
      esac
      command sudo "$@"
      return $?
    fi

    if [ "$__want_s" -eq 1 ] && [ "$__want_i" -eq 0 ] && [ "${#__rest[@]}" -eq 0 ]; then
      local __sh="${SHELL:-$(__ldq_lookup_user_shell "$__target_user")}"
      case "${__sh##*/}" in
        bash)
          if __ldq_can_read_wrapper "$__target_user" "$__ldq_bash_rc"; then
            command sudo "${__flags_no_s[@]}" "$__sh" --rcfile "$__ldq_bash_rc" -i
            return $?
          fi
          ;;
        zsh)
          if [ -d "$__ldq_zdotdir" ] && __ldq_can_read_wrapper "$__target_user" "$__ldq_zdotdir"; then
            command sudo "${__flags_no_s[@]}" env "${__zenv[@]}" "$__sh" -i
            return $?
          fi
          ;;
      esac
      command sudo "$@"
      return $?
    fi

    if [ "$__want_i" -eq 0 ] && [ "$__want_s" -eq 0 ] && [ "${#__rest[@]}" -ge 1 ]; then
      local __cmd="${__rest[0]}"
      case "${__cmd##*/}" in
        bash)
          if __ldq_can_read_wrapper "$__target_user" "$__ldq_bash_rc"; then
            local __login=0 __ok=1 __r
            for __r in "${__rest[@]:1}"; do
              case "$__r" in
                -i) ;;
                -l|--login|-il|-li) __login=1 ;;
                *) __ok=0; break ;;
              esac
            done
            if [ "$__ok" -eq 1 ]; then
              if [ "$__login" -eq 1 ]; then
                command sudo "${__flags[@]}" env LDQ_SHELL_LOGIN=1 "$__cmd" --rcfile "$__ldq_bash_rc" -i
              else
                command sudo "${__flags[@]}" "$__cmd" --rcfile "$__ldq_bash_rc" -i
              fi
              return $?
            fi
          fi
          ;;
        zsh)
          if [ -d "$__ldq_zdotdir" ] && __ldq_can_read_wrapper "$__target_user" "$__ldq_zdotdir"; then
            local __ok=1 __r
            for __r in "${__rest[@]:1}"; do
              case "$__r" in
                -i|-l|--login|-il|-li) ;;
                *) __ok=0; break ;;
              esac
            done
            if [ "$__ok" -eq 1 ]; then
              command sudo "${__flags[@]}" env "${__zenv[@]}" "${__rest[@]}"
              return $?
            fi
          fi
          ;;
      esac
    fi

    command sudo "$@"
  }
fi
`

const zshEnvScript = `# ldq-remote zsh wrapper (.zshenv)
if [[ -n "${LDQ_ORIG_ZDOTDIR+x}" ]]; then
  export ZDOTDIR="$LDQ_ORIG_ZDOTDIR"
else
  unset ZDOTDIR
fi
typeset __ldq_prev_zdotdir="${ZDOTDIR-}"
typeset __ldq_had_prev_zdotdir=${+ZDOTDIR}
if [[ -r "${ZDOTDIR:-$HOME}/.zshenv" ]]; then
  source "${ZDOTDIR:-$HOME}/.zshenv"
fi
if (( ${+ZDOTDIR} != __ldq_had_prev_zdotdir )) || [[ "${ZDOTDIR-}" != "$__ldq_prev_zdotdir" ]]; then
  if (( ${+ZDOTDIR} )); then
    export LDQ_ORIG_ZDOTDIR="$ZDOTDIR"
  else
    unset LDQ_ORIG_ZDOTDIR
  fi
fi
unset __ldq_prev_zdotdir __ldq_had_prev_zdotdir
if [[ -o interactive && -n "${LDQ_ZDOTDIR:-}" ]]; then
  export ZDOTDIR="$LDQ_ZDOTDIR"
fi
`

const zshProfileScript = `# ldq-remote zsh wrapper (.zprofile)
if [[ -n "${LDQ_ORIG_ZDOTDIR+x}" ]]; then
  export ZDOTDIR="$LDQ_ORIG_ZDOTDIR"
else
  unset ZDOTDIR
fi
typeset __ldq_prev_zdotdir="${ZDOTDIR-}"
typeset __ldq_had_prev_zdotdir=${+ZDOTDIR}
if [[ -r "${ZDOTDIR:-$HOME}/.zprofile" ]]; then
  source "${ZDOTDIR:-$HOME}/.zprofile"
fi
if (( ${+ZDOTDIR} != __ldq_had_prev_zdotdir )) || [[ "${ZDOTDIR-}" != "$__ldq_prev_zdotdir" ]]; then
  if (( ${+ZDOTDIR} )); then
    export LDQ_ORIG_ZDOTDIR="$ZDOTDIR"
  else
    unset LDQ_ORIG_ZDOTDIR
  fi
fi
unset __ldq_prev_zdotdir __ldq_had_prev_zdotdir
if [[ -o interactive && -n "${LDQ_ZDOTDIR:-}" ]]; then
  export ZDOTDIR="$LDQ_ZDOTDIR"
fi
`

const zshRcBody = `if [[ -n "${LDQ_ORIG_ZDOTDIR+x}" ]]; then
  export ZDOTDIR="$LDQ_ORIG_ZDOTDIR"
else
  unset ZDOTDIR
fi
typeset __ldq_prev_zdotdir="${ZDOTDIR-}"
typeset __ldq_had_prev_zdotdir=${+ZDOTDIR}
if [[ -r "${ZDOTDIR:-$HOME}/.zshrc" ]]; then
  source "${ZDOTDIR:-$HOME}/.zshrc"
fi
if (( ${+ZDOTDIR} != __ldq_had_prev_zdotdir )) || [[ "${ZDOTDIR-}" != "$__ldq_prev_zdotdir" ]]; then
  if (( ${+ZDOTDIR} )); then
    export LDQ_ORIG_ZDOTDIR="$ZDOTDIR"
  else
    unset LDQ_ORIG_ZDOTDIR
  fi
fi
unset __ldq_prev_zdotdir __ldq_had_prev_zdotdir
if [[ -o login && -n "${LDQ_ZDOTDIR:-}" ]]; then
  export ZDOTDIR="$LDQ_ZDOTDIR"
else
  unset LDQ_ZDOTDIR LDQ_ORIG_ZDOTDIR
fi

if (( $+functions[_zsh_autosuggest_start] )); then
  builtin printf '\033]133;P;ldq_autosuggest=0\033\\'
  return 0
fi

autoload -Uz add-zsh-hook 2>/dev/null
__ldq_cur_uid="${EUID:-$(id -u 2>/dev/null || echo 0)}"
__ldq_prompt_seen=0

__ldq_seed_subshell_history() {
  [[ "$__ldq_cur_uid" == "$__ldq_owner_uid" ]] && return 0
  local __hf="${HISTFILE:-$HOME/.zsh_history}"
  [[ -r "$__hf" ]] || return 0
  command -v base64 >/dev/null 2>&1 || return 0
  local __b64
  __b64="$(tail -n 500 "$__hf" 2>/dev/null | tail -c 49152 | base64 2>/dev/null | tr -d '\r\n')"
  [[ -n "$__b64" ]] && builtin printf '\033]7772;seed;zsh;%s;%s\033\\' "$__ldq_cur_uid" "$__b64"
}
__ldq_seed_subshell_history

__ldq_wrap_prompt() {
  if [[ "$PROMPT" != *$'\033]133;B'* ]]; then
    PROMPT=$'%{\033]133;A\033\\%}'"$PROMPT"$'%{\033]133;B\033\\%}'
  fi
}

__ldq_precmd() {
  local __ldq_rc=$?
  if (( __ldq_prompt_seen )); then
    builtin printf '\033]133;D;%s\033\\' "$__ldq_rc"
  fi
  builtin printf '\033]133;P;ldq_uid=%s\033\\' "$__ldq_cur_uid"
  __ldq_prompt_seen=1
  __ldq_wrap_prompt
  return $__ldq_rc
}

__ldq_preexec() {
  builtin printf '\033]133;C\033\\'
}

if (( $+functions[add-zsh-hook] )); then
  add-zsh-hook precmd __ldq_precmd
  add-zsh-hook preexec __ldq_preexec
else
  precmd_functions+=(__ldq_precmd)
  preexec_functions+=(__ldq_preexec)
fi

if (( ! $+functions[sudo] )) && (( ! $+aliases[sudo] )); then
  __ldq_lookup_user_shell() {
    local __u="$1" __s=""
    if command -v getent >/dev/null 2>&1; then
      __s="$(getent passwd "$__u" 2>/dev/null | cut -d: -f7)"
    elif command -v dscl >/dev/null 2>&1; then
      __s="$(dscl . -read "/Users/$__u" UserShell 2>/dev/null | awk '{print $2}')"
    elif [[ -r /etc/passwd ]]; then
      __s="$(awk -F: -v u="$__u" '$1 == u { print $7; exit }' /etc/passwd 2>/dev/null)"
    fi
    builtin printf '%s' "${__s:-${SHELL:-/bin/zsh}}"
  }

  __ldq_can_read_wrapper() {
    local __u="$1" __p="$2" __cur_u __cur_id
    [[ -r "$__p" ]] || return 1
    case "$__u" in
      root|0|\#0) return 0 ;;
    esac
    __cur_u="$(id -un 2>/dev/null || builtin printf '%s' "${USER:-}")"
    __cur_id="$(id -u 2>/dev/null || builtin printf '')"
    if [[ -n "$__cur_u" && "$__u" == "$__cur_u" ]]; then return 0; fi
    if [[ -n "$__cur_id" && ( "$__u" == "$__cur_id" || "$__u" == "#$__cur_id" ) ]]; then return 0; fi
    return 1
  }

  sudo() {
    emulate -L zsh
    if [[ ! -t 0 || ! -t 1 || $# -eq 0 ]]; then
      command sudo "$@"
      return $?
    fi
    local __want_i=0 __want_s=0 __want_E=0 __target_user="root" __saw_unknown=0
    local -a __flags=() __flags_no_s=() __rest=()
    local __i=1 __n=$# __arg=""
    while (( __i <= __n )); do
      __arg="${@[$__i]}"
      case "$__arg" in
        --)
          (( __i++ ))
          while (( __i <= __n )); do
            __rest+=("${@[$__i]}")
            (( __i++ ))
          done
          break
          ;;
        -i)
          __want_i=1
          __flags+=("$__arg")
          __flags_no_s+=("$__arg")
          ;;
        -s)
          __want_s=1
          __flags+=("$__arg")
          ;;
        -E)
          __want_E=1
          __flags+=("$__arg")
          __flags_no_s+=("$__arg")
          ;;
        -H|-P|-n|-A|-k)
          __flags+=("$__arg")
          __flags_no_s+=("$__arg")
          ;;
        -u)
          __flags+=("$__arg")
          __flags_no_s+=("$__arg")
          (( __i++ ))
          if (( __i <= __n )); then
            __target_user="${@[$__i]}"
            __flags+=("${@[$__i]}")
            __flags_no_s+=("${@[$__i]}")
          else
            __saw_unknown=1
            break
          fi
          ;;
        -g|-p)
          __flags+=("$__arg")
          __flags_no_s+=("$__arg")
          (( __i++ ))
          if (( __i <= __n )); then
            __flags+=("${@[$__i]}")
            __flags_no_s+=("${@[$__i]}")
          else
            __saw_unknown=1
            break
          fi
          ;;
        -*)
          __saw_unknown=1
          break
          ;;
        *)
          while (( __i <= __n )); do
            __rest+=("${@[$__i]}")
            (( __i++ ))
          done
          break
          ;;
      esac
      (( __i++ ))
    done

    if (( __saw_unknown )); then
      command sudo "$@"
      return $?
    fi

    local -a __zenv=(LDQ_ZDOTDIR="$__ldq_zdotdir" ZDOTDIR="$__ldq_zdotdir")
    if (( ! __want_i )) && { (( __want_E )) || [[ "$__target_user" == "$(id -un 2>/dev/null || builtin printf '%s' "${USER:-}")" ]]; }; then
      local __zorig=""
      if [[ -n "${LDQ_ORIG_ZDOTDIR:-}" ]]; then
        __zorig="$LDQ_ORIG_ZDOTDIR"
      elif [[ -n "${ZDOTDIR:-}" && "$ZDOTDIR" != "$__ldq_zdotdir" ]]; then
        __zorig="$ZDOTDIR"
      fi
      if [[ -n "$__zorig" ]]; then
        __zenv+=("LDQ_ORIG_ZDOTDIR=$__zorig")
      fi
    fi

    if (( __want_i && ${#__rest} == 0 )); then
      local __sh="$(__ldq_lookup_user_shell "$__target_user")"
      case "${__sh:t}" in
        bash)
          if __ldq_can_read_wrapper "$__target_user" "$__ldq_bash_rc"; then
            command sudo "${__flags[@]}" env LDQ_SHELL_LOGIN=1 "$__sh" --rcfile "$__ldq_bash_rc" -i
            return $?
          fi
          ;;
        zsh)
          if [[ -d "$__ldq_zdotdir" ]] && __ldq_can_read_wrapper "$__target_user" "$__ldq_zdotdir"; then
            command sudo "${__flags[@]}" env "${__zenv[@]}" "$__sh" -l
            return $?
          fi
          ;;
      esac
      command sudo "$@"
      return $?
    fi

    if (( __want_s && ! __want_i && ${#__rest} == 0 )); then
      local __sh="${SHELL:-$(__ldq_lookup_user_shell "$__target_user")}"
      case "${__sh:t}" in
        bash)
          if __ldq_can_read_wrapper "$__target_user" "$__ldq_bash_rc"; then
            command sudo "${__flags_no_s[@]}" "$__sh" --rcfile "$__ldq_bash_rc" -i
            return $?
          fi
          ;;
        zsh)
          if [[ -d "$__ldq_zdotdir" ]] && __ldq_can_read_wrapper "$__target_user" "$__ldq_zdotdir"; then
            command sudo "${__flags_no_s[@]}" env "${__zenv[@]}" "$__sh" -i
            return $?
          fi
          ;;
      esac
      command sudo "$@"
      return $?
    fi

    if (( ! __want_i && ! __want_s && ${#__rest} >= 1 )); then
      local __cmd="${__rest[1]}"
      case "${__cmd:t}" in
        bash)
          if __ldq_can_read_wrapper "$__target_user" "$__ldq_bash_rc"; then
            local __login=0 __ok=1 __r
            for __r in "${__rest[2,-1]}"; do
              case "$__r" in
                -i) ;;
                -l|--login|-il|-li) __login=1 ;;
                *) __ok=0; break ;;
              esac
            done
            if (( __ok )); then
              if (( __login )); then
                command sudo "${__flags[@]}" env LDQ_SHELL_LOGIN=1 "$__cmd" --rcfile "$__ldq_bash_rc" -i
              else
                command sudo "${__flags[@]}" "$__cmd" --rcfile "$__ldq_bash_rc" -i
              fi
              return $?
            fi
          fi
          ;;
        zsh)
          if [[ -d "$__ldq_zdotdir" ]] && __ldq_can_read_wrapper "$__target_user" "$__ldq_zdotdir"; then
            local __ok=1 __r
            for __r in "${__rest[2,-1]}"; do
              case "$__r" in
                -i|-l|--login|-il|-li) ;;
                *) __ok=0; break ;;
              esac
            done
            if (( __ok )); then
              command sudo "${__flags[@]}" env "${__zenv[@]}" "${__rest[@]}"
              return $?
            fi
          fi
          ;;
      esac
    fi

    command sudo "$@"
  }
fi
`

const zshLoginScript = `# ldq-remote zsh wrapper (.zlogin)
if [[ -n "${LDQ_ORIG_ZDOTDIR+x}" ]]; then
  export ZDOTDIR="$LDQ_ORIG_ZDOTDIR"
else
  unset ZDOTDIR
fi
unset LDQ_ZDOTDIR LDQ_ORIG_ZDOTDIR
if [[ -r "${ZDOTDIR:-$HOME}/.zlogin" ]]; then
  source "${ZDOTDIR:-$HOME}/.zlogin"
fi
`

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func buildIntegrationHeader(uid int, rcPath, zdir string) string {
	return fmt.Sprintf("# ldq-remote shell integration (OSC 133) - generated automatically\n__ldq_owner_uid=%s\n__ldq_bash_rc=%s\n__ldq_zdotdir=%s\n\n",
		shellSingleQuote(fmt.Sprintf("%d", uid)),
		shellSingleQuote(rcPath),
		shellSingleQuote(zdir),
	)
}

func writeIntegrationFile(path, content string, uid, gid int) error {
	if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
		return nil
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	chownPathIfRoot(tmp, uid, gid)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func ensureUnixShellIntegrationFiles(uid, gid int) (rcPath, zdir string, err error) {
	baseDir := filepath.Join(os.TempDir(), fmt.Sprintf("ldq-term-int-%d", uid))
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return "", "", err
	}
	_ = os.Chmod(baseDir, 0o700)
	chownPathIfRoot(baseDir, uid, gid)

	zdir = filepath.Join(baseDir, "zsh")
	if err := os.MkdirAll(zdir, 0o700); err != nil {
		return "", "", err
	}
	_ = os.Chmod(zdir, 0o700)
	chownPathIfRoot(zdir, uid, gid)

	rcPath = filepath.Join(baseDir, "bash_init.sh")
	header := buildIntegrationHeader(uid, rcPath, zdir)
	if err := writeIntegrationFile(rcPath, header+bashIntegrationBody, uid, gid); err != nil {
		return "", "", err
	}

	files := map[string]string{
		".zshenv":   zshEnvScript,
		".zprofile": zshProfileScript,
		".zshrc":    header + zshRcBody,
		".zlogin":   zshLoginScript,
	}
	for name, content := range files {
		if err := writeIntegrationFile(filepath.Join(zdir, name), content, uid, gid); err != nil {
			return "", "", err
		}
	}
	return rcPath, zdir, nil
}

// prepareUnixShellIntegration injects lightweight OSC 133 hooks for bash/zsh without touching user dotfiles.
// Shells that natively provide inline history suggestions (pwsh, fish) are skipped automatically.
func prepareUnixShellIntegration(shellID string, origArgs []string, env []string, uid, gid int) ([]string, []string, bool) {
	sid := strings.ToLower(strings.TrimSpace(shellID))
	switch sid {
	case "pwsh", "powershell", "fish":
		return origArgs, env, false
	case "bash":
		rcPath, _, err := ensureUnixShellIntegrationFiles(uid, gid)
		if err != nil {
			return origArgs, env, false
		}
		outEnv := slices.Clone(env)
		if slices.Contains(origArgs, "-l") || slices.Contains(origArgs, "--login") {
			outEnv = upsertEnv(outEnv, "LDQ_SHELL_LOGIN", "1")
		}
		// GNU bash ignores --rcfile when combined with -l, so bash_init.sh sources login profiles itself.
		return []string{"--rcfile", rcPath, "-i"}, outEnv, true

	case "zsh":
		_, zdir, err := ensureUnixShellIntegrationFiles(uid, gid)
		if err != nil {
			return origArgs, env, false
		}
		outEnv := slices.Clone(env)
		if orig, ok := getEnvVal(outEnv, "ZDOTDIR"); ok {
			outEnv = upsertEnv(outEnv, "LDQ_ORIG_ZDOTDIR", orig)
		}
		outEnv = upsertEnv(outEnv, "LDQ_ZDOTDIR", zdir)
		outEnv = upsertEnv(outEnv, "ZDOTDIR", zdir)
		return origArgs, outEnv, true

	default:
		return origArgs, env, false
	}
}
