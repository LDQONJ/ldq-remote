//go:build !windows && !linux && !(darwin && cgo)

package main

type TrayController struct{}

func StartTray(_ TrayCallbacks) (*TrayController, error) {
	return &TrayController{}, nil
}

func (t *TrayController) UpdateStatus(_ bool, _, _ string) {}

func (t *TrayController) UpdateState(_ TrayState) {}

func (t *TrayController) SetWindowVisible(_ bool) {}

func (t *TrayController) ShowNotification(_, _ string) {}

func (t *TrayController) ClearNotification() {}

func (t *TrayController) Close() {}

func platformHideToTray() {}

func platformShowMainWindow() {}

func platformInitWindowVisibility(_ bool) {}

func platformHasActiveTray() bool { return false }
