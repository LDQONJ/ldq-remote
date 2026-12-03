//go:build !windows

package main

type TrayCallbacks struct {
	OnOpen        func()
	OnRestartHost func()
	OnRestoreDisp func()
	OnQuit        func()
}

type TrayController struct{}

func StartTray(_ TrayCallbacks) (*TrayController, error) {
	return &TrayController{}, nil
}

func (t *TrayController) UpdateStatus(_ bool, _, _ string) {}

func (t *TrayController) Close() {}
