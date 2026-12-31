package main

import (
	"strings"
	"testing"
)

func TestClassifyMacAudioDriverStatus(t *testing.T) {
	cases := []struct {
		name           string
		probe          macAudioDriverProbe
		wantState      string
		wantDetailPart string
	}{
		{
			name: "ready without update",
			probe: macAudioDriverProbe{
				Installed:        true,
				Active:           true,
				BundledAvailable: true,
			},
			wantState:      "ready",
			wantDetailPart: "LDQ Remote Microphone",
		},
		{
			name: "ready with update available",
			probe: macAudioDriverProbe{
				Installed:        true,
				Active:           true,
				BundledAvailable: true,
				UpdateAvailable:  true,
			},
			wantState:      "update_available",
			wantDetailPart: "新版驱动",
		},
		{
			name: "installed but not loaded by coreaudiod",
			probe: macAudioDriverProbe{
				Installed:        true,
				Active:           false,
				BundledAvailable: true,
			},
			wantState:      "not_loaded",
			wantDetailPart: "尚未加载",
		},
		{
			name: "not installed but blackhole fallback present",
			probe: macAudioDriverProbe{
				Installed:          false,
				Active:             false,
				BundledAvailable:   true,
				BlackHoleAvailable: true,
			},
			wantState:      "blackhole_fallback",
			wantDetailPart: "BlackHole 2ch",
		},
		{
			name: "not installed with bundled driver available",
			probe: macAudioDriverProbe{
				Installed:        false,
				Active:           false,
				BundledAvailable: true,
			},
			wantState:      "not_installed",
			wantDetailPart: "一键安装",
		},
		{
			name:           "not installed without bundled driver",
			probe:          macAudioDriverProbe{},
			wantState:      "not_installed",
			wantDetailPart: ".pkg",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyMacAudioDriverStatus(tc.probe)
			if got.State != tc.wantState {
				t.Fatalf("state=%q, want %q (detail=%q)", got.State, tc.wantState, got.Detail)
			}
			if !strings.Contains(got.Detail, tc.wantDetailPart) {
				t.Fatalf("detail=%q does not contain %q", got.Detail, tc.wantDetailPart)
			}
		})
	}
}
