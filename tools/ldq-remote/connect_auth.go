package main

import (
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
)

const connectAuthCanceledToken = "AUTH_CANCELED"

var (
	errConnectAuthCanceled    = errors.New(connectAuthCanceledToken)
	errConnectAuthUnavailable = errors.New("当前系统未配置可用的身份验证方式（Windows Hello / Touch ID 或锁屏密码）")
	errConnectAuthBusy        = errors.New("正在进行身份验证，请先完成当前验证")

	connectAuthInProgress atomic.Bool
)

func isConnectAuthCanceled(err error) bool {
	return errors.Is(err, errConnectAuthCanceled)
}

func isConnectAuthUnavailable(err error) bool {
	return errors.Is(err, errConnectAuthUnavailable)
}

func formatConnectAuthTargetLabel(p RemoteHostProfile) string {
	for _, s := range []string{p.Name, p.TunnelRoom, p.Host} {
		if t := strings.TrimSpace(s); t != "" {
			return t
		}
	}
	return "远程设备"
}

func (a *App) verifyProfileConnectAuth(profile RemoteHostProfile, actionLabel string, preferForeground bool) error {
	if !profile.RequireAuthBeforeConnect {
		return nil
	}
	label := formatConnectAuthTargetLabel(profile)
	return authenticateDeviceAction("验证身份", actionLabel+"「"+label+"」", preferForeground)
}

func authenticateDeviceAction(title, subtitle string, preferForeground bool) error {
	if !connectAuthInProgress.CompareAndSwap(false, true) {
		return errConnectAuthBusy
	}
	defer connectAuthInProgress.Store(false)
	return platformAuthenticateUser(title, subtitle, preferForeground)
}

func (a *App) SetProfileRequireAuthBeforeConnect(id string, enabled bool) (RemoteClientSnapshot, error) {
	return a.setProfileRequireAuthBeforeConnect(id, enabled, false)
}

func (a *App) setProfileRequireAuthBeforeConnect(id string, enabled bool, preferForeground bool) (RemoteClientSnapshot, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return RemoteClientSnapshot{}, errors.New("未指定远端设备")
	}

	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)
	a.clientMu.Lock()
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, err
	}
	idx := -1
	for i := range profiles {
		if profiles[i].ID == cleanID {
			idx = i
			break
		}
	}
	if idx < 0 {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, errors.New("未找到指定的远端设备配置")
	}
	current := profiles[idx]
	a.clientMu.Unlock()

	if current.RequireAuthBeforeConnect == enabled {
		return a.GetRemoteClientSnapshot()
	}

	label := formatConnectAuthTargetLabel(current)
	subtitle := "开启「" + label + "」连接前验证身份"
	if !enabled {
		subtitle = "关闭「" + label + "」连接前验证身份"
	}

	authErr := authenticateDeviceAction("验证身份", subtitle, preferForeground)
	if authErr != nil {
		if !enabled && isConnectAuthUnavailable(authErr) {
			// Prevent lock-out when the OS no longer has Hello/Touch ID or a lock password configured.
		} else {
			return RemoteClientSnapshot{}, authErr
		}
	}

	a.clientMu.Lock()
	profiles, err = loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, err
	}
	updatedIdx := -1
	var updated RemoteHostProfile
	for i := range profiles {
		if profiles[i].ID == cleanID {
			profiles[i].RequireAuthBeforeConnect = enabled
			updated = profiles[i]
			updatedIdx = i
			break
		}
	}
	if updatedIdx < 0 {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, errors.New("未找到指定的远端设备配置")
	}
	if err := saveRemoteProfilesAtomic(profilesPath, profiles); err != nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, err
	}
	var liveBridge *viewerSessionBridge
	if active := a.activeClients[cleanID]; active != nil && !active.closed {
		active.profile.RequireAuthBeforeConnect = enabled
		liveBridge = active.viewerBridge
	}
	a.clientMu.Unlock()

	if liveBridge != nil {
		liveBridge.SendStreamConfig(updated)
	}
	a.emitRemoteHostsUpdatedAsync()
	return a.GetRemoteClientSnapshot()
}
