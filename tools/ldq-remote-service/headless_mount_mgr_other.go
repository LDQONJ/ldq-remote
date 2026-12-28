//go:build !linux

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
	return nil, errors.New("FUSE 远程文件系统挂载仅支持 Linux 系统")
}

func RunForegroundRemoteMount(_ context.Context, _ ForegroundMountOptions) error {
	return errors.New("FUSE 远程文件系统挂载仅支持 Linux 系统")
}
