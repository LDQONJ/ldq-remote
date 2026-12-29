//go:build windows

package main

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf16"
)

func chownPathIfRoot(path string, uid, gid int) {}

// buildWinPowerShellNestedWrappers defines lightweight global `powershell` and `cmd` wrappers
// so launching Windows PowerShell 5.1 or cmd.exe interactively inside pwsh (or powershell)
// activates ldq inline suggestions cleanly and restores parent state on exit.
func buildWinPowerShellNestedWrappers(parentSuggestFlag int, ps51Enc string) string {
	return fmt.Sprintf(`
  if (-not (Test-Path Function:\powershell)) {
    function global:powershell {
      $__ldq_interactive = (-not [Console]::IsInputRedirected) -and (-not [Console]::IsOutputRedirected)
      $__ldq_ok = $__ldq_interactive
      foreach ($__a in $args) {
        if ($__a -notmatch '^(?i)-nologo$') { $__ldq_ok = $false; break }
      }
      $__ldq_exe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
      if ($__ldq_ok -and (Test-Path $__ldq_exe)) {
        $__ldq_e = [char]27
        [Console]::Write("${__ldq_e}]133;P;ldq_autosuggest=1;ldq_cmd_mode=0${__ldq_e}\")
        try {
          & $__ldq_exe @args -NoExit -EncodedCommand '%s'
        } finally {
          [Console]::Write("${__ldq_e}]133;P;ldq_autosuggest=%d;ldq_cmd_mode=0${__ldq_e}\")
        }
      } else {
        & $__ldq_exe @args
      }
    }
  }
  if (-not (Test-Path Function:\powershell.exe)) {
    function global:powershell.exe { powershell @args }
  }
  if (-not (Test-Path Function:\cmd)) {
    function global:cmd {
      $__ldq_interactive = (-not [Console]::IsInputRedirected) -and (-not [Console]::IsOutputRedirected)
      $__ldq_exe = if ($env:ComSpec) { $env:ComSpec } else { Join-Path $env:SystemRoot 'System32\cmd.exe' }
      if ($__ldq_interactive -and $args.Count -eq 0 -and (Test-Path $__ldq_exe)) {
        $__ldq_e = [char]27
        $__ldq_old_p = $env:PROMPT
        if ([string]::IsNullOrWhiteSpace($__ldq_old_p)) {
          $env:PROMPT = '$E]133;A$E\$P$G$E]133;B$E\'
        } elseif ($__ldq_old_p -notlike '*]133;B*') {
          $env:PROMPT = '$E]133;A$E\' + $__ldq_old_p + '$E]133;B$E\'
        }
        [Console]::Write("${__ldq_e}]133;P;ldq_autosuggest=1;ldq_cmd_mode=1${__ldq_e}\")
        try {
          & $__ldq_exe
        } finally {
          if ($null -eq $__ldq_old_p) {
            Remove-Item Env:\PROMPT -ErrorAction SilentlyContinue
          } else {
            $env:PROMPT = $__ldq_old_p
          }
          [Console]::Write("${__ldq_e}]133;P;ldq_autosuggest=%d;ldq_cmd_mode=0${__ldq_e}\")
        }
      } else {
        & $__ldq_exe @args
      }
    }
  }
  if (-not (Test-Path Function:\cmd.exe)) {
    function global:cmd.exe { cmd @args }
  }
`, ps51Enc, parentSuggestFlag, parentSuggestFlag)
}

// winPowerShellIntegrationBase runs via `-NoExit -EncodedCommand` (compatible with default
// Restricted ExecutionPolicy, executes after $PROFILE). If the user upgraded PSReadLine and
// enabled native PredictionSource on Windows PowerShell 5.1, it yields automatically via
// OSC 133;P;ldq_autosuggest=0; otherwise it emits OSC 133;A/B/C/D for ldq inline suggestions.
const winPowerShellIntegrationBase = `try {
  Microsoft.PowerShell.Core\Set-StrictMode -Off
  $__ldq_e = [char]27
  $__ldq_opt = $null
  if (Get-Command Get-PSReadLineOption -ErrorAction SilentlyContinue) {
    $__ldq_opt = Get-PSReadLineOption -ErrorAction SilentlyContinue
  }
  $__ldq_has_pred = $false
  if ($null -ne $__ldq_opt -and $null -ne $__ldq_opt.PSObject.Properties['PredictionSource']) {
    $__ldq_ps = [string]$__ldq_opt.PredictionSource
    if ($__ldq_ps -and $__ldq_ps -ne 'None') {
      $__ldq_has_pred = $true
    }
  }
  if ($__ldq_has_pred) {
    [Console]::Write("${__ldq_e}]133;P;ldq_autosuggest=0${__ldq_e}\")
  } else {
    $global:__ldq_prompt_seen = $false
    $global:__ldq_orig_prompt = if (Test-Path Function:\prompt) { $function:prompt } else { $null }
    function global:prompt {
      $__ldq_ok = $?
      Microsoft.PowerShell.Core\Set-StrictMode -Off
      $__ldq_ec = $global:LASTEXITCODE
      $__ldq_e = [char]27
      if ($global:__ldq_prompt_seen) {
        $__ldq_rc = if ($__ldq_ok) { 0 } else { 1 }
        [Console]::Write("${__ldq_e}]133;D;${__ldq_rc}${__ldq_e}\")
      }
      $global:__ldq_prompt_seen = $true
      [Console]::Write("${__ldq_e}]133;A${__ldq_e}\")
      $__ldq_out = ''
      if ($null -ne $global:__ldq_orig_prompt) {
        $global:LASTEXITCODE = $__ldq_ec
        $__ldq_res = & $global:__ldq_orig_prompt
        if ($null -ne $__ldq_res) {
          $__ldq_out = [string]::Join('', @($__ldq_res))
        }
      } else {
        $__ldq_out = "PS $($executionContext.SessionState.Path.CurrentLocation)$('>' * ($nestedPromptLevel + 1)) "
      }
      $global:LASTEXITCODE = $__ldq_ec
      if ($__ldq_out -match '\]133;B') {
        return $__ldq_out
      }
      return "${__ldq_out}${__ldq_e}]133;B${__ldq_e}\"
    }
    if (Test-Path Function:\PSConsoleHostReadLine) {
      $global:__ldq_orig_readline = $function:PSConsoleHostReadLine
      function global:PSConsoleHostReadLine {
        $__ldq_line = & $global:__ldq_orig_readline
        $__ldq_e = [char]27
        [Console]::Write("${__ldq_e}]133;C${__ldq_e}\")
        return $__ldq_line
      }
    }
  }
} catch {}
`

func buildWinPowerShell51Script() string {
	// Nested `powershell` inside Windows PowerShell 5.1 inherits the same integration script.
	// Use base script (without recursive wrapper nesting) for nested calls to keep cmdline compact.
	baseEnc := encodePowerShellEncodedCommand(winPowerShellIntegrationBase)
	wrappers := buildWinPowerShellNestedWrappers(1, baseEnc)
	return "try {\n" + wrappers + "\n} catch {}\n" + winPowerShellIntegrationBase
}

func buildWinPwshBridgeScript() string {
	// pwsh (PowerShell 7+) keeps its own PSReadLine native suggestions untouched (standby mode);
	// only interactive child `powershell` (5.1) / `cmd` sessions wake ldq inline suggestions.
	baseEnc := encodePowerShellEncodedCommand(winPowerShellIntegrationBase)
	wrappers := buildWinPowerShellNestedWrappers(0, baseEnc)
	return "try {\n  Microsoft.PowerShell.Core\\Set-StrictMode -Off\n" + wrappers + "\n} catch {}\n"
}

func encodePowerShellEncodedCommand(script string) string {
	u16 := utf16.Encode([]rune(script))
	raw := make([]byte, len(u16)*2)
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(raw[i*2:], v)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func hasExplicitPowerShellCommandArg(args []string) bool {
	for _, a := range args {
		low := strings.ToLower(strings.TrimSpace(a))
		switch low {
		case "-c", "-command", "-enc", "-encodedcommand", "-e", "-f", "-file":
			return true
		}
	}
	return false
}

// prepareWindowsShellIntegration injects lightweight OSC 133 hooks for cmd.exe and Windows PowerShell 5.1,
// and installs a standby nested-shell bridge on PowerShell 7+ (pwsh) so pwsh itself stays 100% native
// while interactive `powershell` / `cmd` subshells launched inside pwsh still get ldq inline suggestions.
func prepareWindowsShellIntegration(shellID string, origArgs []string, overrides map[string]string) (outArgs []string, outEnv map[string]string, suggestEnabled, suggestStandby bool) {
	sid := strings.ToLower(strings.TrimSpace(shellID))
	switch sid {
	case "cmd":
		origPrompt := os.Getenv("PROMPT")
		if strings.TrimSpace(origPrompt) == "" {
			origPrompt = "$P$G"
		}
		if !strings.Contains(origPrompt, "]133;B") {
			overrides["PROMPT"] = "$E]133;A$E\\" + origPrompt + "$E]133;B$E\\"
		}
		return origArgs, overrides, true, false

	case "powershell":
		if hasExplicitPowerShellCommandArg(origArgs) {
			return origArgs, overrides, false, false
		}
		outArgs = slices.Clone(origArgs)
		outArgs = append(outArgs, "-NoExit", "-EncodedCommand", encodePowerShellEncodedCommand(buildWinPowerShell51Script()))
		return outArgs, overrides, true, false

	case "pwsh":
		if hasExplicitPowerShellCommandArg(origArgs) {
			return origArgs, overrides, false, false
		}
		outArgs = slices.Clone(origArgs)
		outArgs = append(outArgs, "-NoExit", "-EncodedCommand", encodePowerShellEncodedCommand(buildWinPwshBridgeScript()))
		return outArgs, overrides, true, true

	default:
		return origArgs, overrides, false, false
	}
}
