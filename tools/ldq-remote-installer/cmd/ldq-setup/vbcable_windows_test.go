//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	installer "com.ldq/ldq-installer"
)

func TestVBCableSetup(t *testing.T) {
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	for _, name := range []string{"VBCABLE_Setup_x64.exe", "driver.inf", "readme.txt"} {
		w, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(w, "test-only")
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, installer.VBCableArchive)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data.Bytes()))
	for _, tc := range []struct {
		name                         string
		pre, post                    bool
		sha                          string
		rc                           int
		wantRun, wantReboot, wantErr bool
	}{
		{"new", false, true, hash, 0, true, true, false},
		{"already installed", true, true, hash, 0, false, false, false},
		{"reboot pending", false, false, hash, 3010, true, true, false},
		{"driver refused", false, false, hash, 1, true, false, true},
		{"missing after install", false, false, hash, 0, true, false, true},
		{"corrupt package", false, false, "bad", 0, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var work string
			detect := func() (bool, error) {
				if work != "" {
					return tc.post, nil
				}
				return tc.pre, nil
			}
			run := func(exe string, args []string, cwd string, timeout time.Duration) (int, string, error) {
				if work != "" || exe != filepath.Join(cwd, "VBCABLE_Setup_x64.exe") || !slices.Equal(args, []string{"-i", "-h"}) {
					t.Fatalf("unexpected driver invocation: %s %v", exe, args)
				}
				work = cwd
				for _, p := range []string{exe, filepath.Join(cwd, "readme.txt"), filepath.Join(cwd, "driver.inf")} {
					if b, err := os.ReadFile(p); err != nil || string(b) != "test-only" {
						t.Fatalf("missing or modified driver file: %s", p)
					}
				}
				if tc.rc != 0 {
					return tc.rc, "", errors.New("test error")
				}
				return 0, "", nil
			}
			files := []installer.ManifestFile{{Path: installer.VBCableArchive, SHA256: tc.sha}}
			reboot, err := installVBCable(dir, files, detect, run, t.Logf)
			if (err != nil) != tc.wantErr || reboot != tc.wantReboot || (work != "") != tc.wantRun {
				t.Fatalf("reboot=%v work=%q err=%v", reboot, work, err)
			}
			if work != "" {
				if _, err := os.Stat(work); !os.IsNotExist(err) {
					t.Fatal("driver temp dir left behind")
				}
			}
		})
	}
}

func TestRestoreOnlyDisplacedAudioDefaults(t *testing.T) {
	cable := audioEndpoint{id: "VB", cable: true}
	speaker := audioEndpoint{id: "speaker"}
	if !displacedDefault(speaker, cable) || displacedDefault(speaker, audioEndpoint{id: "headset"}) ||
		displacedDefault(speaker, speaker) || displacedDefault(audioEndpoint{}, cable) ||
		displacedDefault(cable, cable) || displacedDefault(speaker, audioEndpoint{}) {
		t.Fatal("unexpected audio role restoration")
	}
}
