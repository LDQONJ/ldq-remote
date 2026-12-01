package tunnel

import (
	"errors"
	"fmt"
	"strings"
)

const VddExitRebootRequired = 3010

var ErrVddRebootRequired = errors.New("虚拟显示驱动需要重启电脑以生效")

func IsVddRebootRequiredError(err error) bool {
	return errors.Is(err, ErrVddRebootRequired)
}

func isVddRebootRequiredSignal(exitCode int, output string, err error) bool {
	if exitCode == VddExitRebootRequired || errors.Is(err, ErrVddRebootRequired) {
		return true
	}
	combined := strings.ToLower(output)
	if err != nil {
		combined += " " + strings.ToLower(err.Error())
	}
	for _, marker := range []string{
		"reboot is required",
		"no reboot pending",
		"reboot pending",
		"reboot required",
		"need restart",
		"needrestart",
		"error(14)",
		"exit status 3010",
		"error: 3010",
		"error code 3010",
		"返回错误码 3010",
	} {
		if strings.Contains(combined, marker) {
			return true
		}
	}
	return false
}

func formatVddDevNodeProblem(prob uint32, hasProblemFlag bool, started bool) string {
	const (
		cmProbNeedRestart = 14
		cmProbDisabled    = 22
	)
	if prob == cmProbNeedRestart {
		return "NeedRestart"
	}
	if prob == cmProbDisabled {
		return "Disabled"
	}
	if prob != 0 || hasProblemFlag {
		return fmt.Sprintf("Error(%d)", prob)
	}
	if !started {
		return "Stopped"
	}
	return "OK"
}
