package tunnel

import (
	"errors"
	"fmt"
	"testing"
)

func TestIsVddRebootRequiredSignal(t *testing.T) {
	cases := []struct {
		name     string
		exitCode int
		output   string
		err      error
		want     bool
	}{
		{
			name:     "exit code 3010",
			exitCode: 3010,
			want:     true,
		},
		{
			name: "wrapped ErrVddRebootRequired",
			err:  fmt.Errorf("wrapped: %w", ErrVddRebootRequired),
			want: true,
		},
		{
			name:   "nefconw success needing reboot",
			output: "INF file installed successfully, but a reboot is required",
			want:   true,
		},
		{
			name:     "nefconw blocked by existing reboot pending",
			exitCode: 1,
			output:   "The installation encountered an error, make sure there's no reboot pending and try again afterwards",
			want:     true,
		},
		{
			name:   "cm prob need restart text",
			output: "Error(14) Parsec Virtual Display Adapter",
			want:   true,
		},
		{
			name:     "signature error does not false trigger reboot",
			exitCode: 1,
			output:   "0xE0000243 Authenticode signature not established as trusted",
			err:      errors.New("exit status 1"),
			want:     false,
		},
		{
			name:     "unrelated path containing 3010 digits does not false trigger",
			exitCode: 1,
			output:   `Failed opening C:\build30100\mm.inf`,
			err:      errors.New("exit status 1"),
			want:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isVddRebootRequiredSignal(tc.exitCode, tc.output, tc.err); got != tc.want {
				t.Fatalf("isVddRebootRequiredSignal(%d, %q, %v) = %v, want %v", tc.exitCode, tc.output, tc.err, got, tc.want)
			}
		})
	}
}

func TestFormatVddDevNodeProblem(t *testing.T) {
	if got := formatVddDevNodeProblem(14, true, false); got != "NeedRestart" {
		t.Fatalf("prob=14 => %q, want NeedRestart", got)
	}
	if got := formatVddDevNodeProblem(22, true, false); got != "Disabled" {
		t.Fatalf("prob=22 => %q, want Disabled", got)
	}
	if got := formatVddDevNodeProblem(43, true, false); got != "Error(43)" {
		t.Fatalf("prob=43 => %q, want Error(43)", got)
	}
	if got := formatVddDevNodeProblem(0, false, false); got != "Stopped" {
		t.Fatalf("stopped => %q, want Stopped", got)
	}
	if got := formatVddDevNodeProblem(0, false, true); got != "OK" {
		t.Fatalf("started => %q, want OK", got)
	}
}
