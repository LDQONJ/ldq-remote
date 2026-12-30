//go:build windows

package main

import (
	"strings"
	"testing"
)

func TestClassifyVBCableStatus(t *testing.T) {
	cases := []struct {
		name           string
		regInstalled   bool
		insp           vbCableEndpointInspection
		activeChecked  bool
		archiveAvail   bool
		wantState      string
		wantInstalled  bool
		wantActive     bool
		wantDisabled   bool
		wantDetailPart string
	}{
		{
			name:           "not installed with archive",
			regInstalled:   false,
			insp:           vbCableEndpointInspection{InputState: vbEndpointMissing, OutputState: vbEndpointMissing},
			activeChecked:  true,
			archiveAvail:   true,
			wantState:      vbCableStateNotInstalled,
			wantInstalled:  false,
			wantActive:     false,
			wantDisabled:   false,
			wantDetailPart: "未安装",
		},
		{
			name:           "uninstalled with stale not_present cache",
			regInstalled:   false,
			insp:           vbCableEndpointInspection{InputState: vbEndpointNotPresent, OutputState: vbEndpointNotPresent},
			activeChecked:  true,
			archiveAvail:   false,
			wantState:      vbCableStateNotInstalled,
			wantInstalled:  false,
			wantActive:     false,
			wantDisabled:   false,
			wantDetailPart: "便携版",
		},
		{
			name:           "installed and ready",
			regInstalled:   true,
			insp:           vbCableEndpointInspection{InputState: vbEndpointActive, OutputState: vbEndpointActive},
			activeChecked:  true,
			archiveAvail:   true,
			wantState:      vbCableStateReady,
			wantInstalled:  true,
			wantActive:     true,
			wantDisabled:   false,
			wantDetailPart: "已就绪",
		},
		{
			name:           "installed but both endpoints disabled in sound settings",
			regInstalled:   true,
			insp:           vbCableEndpointInspection{InputState: vbEndpointDisabled, OutputState: vbEndpointDisabled},
			activeChecked:  true,
			archiveAvail:   true,
			wantState:      vbCableStateDisabled,
			wantInstalled:  true,
			wantActive:     false,
			wantDisabled:   true,
			wantDetailPart: "均已禁用",
		},
		{
			name:           "installed but CABLE Input disabled",
			regInstalled:   true,
			insp:           vbCableEndpointInspection{InputState: vbEndpointDisabled, OutputState: vbEndpointActive},
			activeChecked:  true,
			archiveAvail:   true,
			wantState:      vbCableStateDisabled,
			wantInstalled:  true,
			wantActive:     false,
			wantDisabled:   true,
			wantDetailPart: "CABLE Input 已禁用",
		},
		{
			name:           "installed but CABLE Output disabled",
			regInstalled:   true,
			insp:           vbCableEndpointInspection{InputState: vbEndpointActive, OutputState: vbEndpointDisabled},
			activeChecked:  true,
			archiveAvail:   true,
			wantState:      vbCableStateDisabled,
			wantInstalled:  true,
			wantActive:     false,
			wantDisabled:   true,
			wantDetailPart: "CABLE Output 已禁用",
		},
		{
			name:           "installed but disabled in device manager (not_present)",
			regInstalled:   true,
			insp:           vbCableEndpointInspection{InputState: vbEndpointNotPresent, OutputState: vbEndpointNotPresent},
			activeChecked:  true,
			archiveAvail:   true,
			wantState:      vbCableStateDisabled,
			wantInstalled:  true,
			wantActive:     false,
			wantDisabled:   true,
			wantDetailPart: "已被停用",
		},
		{
			name:           "installed fresh before reboot (missing endpoints)",
			regInstalled:   true,
			insp:           vbCableEndpointInspection{InputState: vbEndpointMissing, OutputState: vbEndpointMissing},
			activeChecked:  true,
			archiveAvail:   true,
			wantState:      vbCableStateNeedsRestart,
			wantInstalled:  true,
			wantActive:     false,
			wantDisabled:   false,
			wantDetailPart: "重启电脑",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyVBCableStatus(tc.regInstalled, tc.insp, tc.activeChecked, tc.archiveAvail)
			if got.State != tc.wantState || got.Installed != tc.wantInstalled || got.Active != tc.wantActive || got.Disabled != tc.wantDisabled {
				t.Fatalf("unexpected status: %+v", got)
			}
			if !strings.Contains(got.Detail, tc.wantDetailPart) {
				t.Fatalf("detail %q does not contain %q", got.Detail, tc.wantDetailPart)
			}
		})
	}
}

func TestMergeEndpointStatePriority(t *testing.T) {
	if got := mergeEndpointState(vbEndpointNotPresent, vbEndpointActive); got != vbEndpointActive {
		t.Fatalf("active should outrank not_present, got %q", got)
	}
	if got := mergeEndpointState(vbEndpointNotPresent, vbEndpointDisabled); got != vbEndpointDisabled {
		t.Fatalf("disabled should outrank not_present, got %q", got)
	}
	if got := mergeEndpointState(vbEndpointDisabled, vbEndpointNotPresent); got != vbEndpointDisabled {
		t.Fatalf("disabled should stay ahead of not_present, got %q", got)
	}
	if got := mergeEndpointState(vbEndpointMissing, vbEndpointNotPresent); got != vbEndpointNotPresent {
		t.Fatalf("not_present should outrank missing, got %q", got)
	}
}

func TestInspectVBCableEndpointsDirectSmoke(t *testing.T) {
	insp, err := inspectVBCableEndpointsDirect()
	if err != nil {
		t.Fatalf("inspectVBCableEndpointsDirect failed: %v", err)
	}
	st := classifyVBCableStatus(vbCableRegistryInstalled(), insp, true, false)
	t.Logf("live VB-CABLE status: state=%s installed=%v active=%v disabled=%v in=%s out=%s detail=%s",
		st.State, st.Installed, st.Active, st.Disabled, st.InputState, st.OutputState, st.Detail)
}
