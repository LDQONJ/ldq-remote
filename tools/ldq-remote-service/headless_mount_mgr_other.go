//go:build !linux && !windows && !darwin

package tunnel

import (
	"context"
	"errors"
)

type HeadlessMountManager struct{}

func NewHeadlessMountManager(_ string, _ func() ServiceConfig) *HeadlessMountManager {
	return &HeadlessMountManager{}
}

func (m *HeadlessMountManager) SetTunnelPool(_ *HeadlessTunnelPool) {}
func (m *HeadlessMountManager) StartAutoMounts()                    {}
func (m *HeadlessMountManager) StopPeer(_ string)                   {}
func (m *HeadlessMountManager) SyncPeer(_ HeadlessPeerProfile)      {}
func (m *HeadlessMountManager) Statuses() []HeadlessMountStatus     { return nil }
func (m *HeadlessMountManager) Close()                              {}

func (m *HeadlessMountManager) HandleMountOp(_ HeadlessMountOpRequest) ([]HeadlessMountStatus, error) {
	return nil, errors.New("当前系统暂不支持远程文件系统挂载")
}

func RunForegroundRemoteMount(_ context.Context, _ ForegroundMountOptions) error {
	return errors.New("当前系统暂不支持远程文件系统挂载")
}
