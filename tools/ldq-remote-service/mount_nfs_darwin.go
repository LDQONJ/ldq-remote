//go:build darwin

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	nfs "github.com/willscott/go-nfs"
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
	return nil, errors.New("macOS 暂不支持后台挂载托管，请直接运行 `ldq mount <设备> [目录]`（零驱动 NFSv3 前台挂载）")
}

func unmountMacOSPath(mountPoint string) (lazy bool) {
	mp := strings.TrimSpace(mountPoint)
	if mp == "" {
		return false
	}
	if out, err := exec.Command("umount", mp).CombinedOutput(); err == nil {
		return false
	} else if len(out) > 0 {
		log.Printf("[mount] ⚠️ 常规卸载 %s 返回: %s，尝试强制卸载", mp, strings.Join(strings.Fields(string(out)), " "))
	}
	for _, cmdArgs := range [][]string{
		{"diskutil", "unmount", "force", mp},
		{"umount", "-f", mp},
	} {
		if bin, err := exec.LookPath(cmdArgs[0]); err == nil {
			if err := exec.Command(bin, cmdArgs[1:]...).Run(); err == nil {
				return true
			}
		}
	}
	return true
}

// RunForegroundRemoteMount mounts the remote peer filesystem on macOS via a zero-driver,
// loopback-only pure-Go NFSv3 server (no kernel extensions / macFUSE required).
func RunForegroundRemoteMount(ctx context.Context, opts ForegroundMountOptions) error {
	mp := strings.TrimSpace(opts.MountPoint)
	if mp == "" {
		mp = DefaultMountPointForPeer(opts.Peer.Name)
	}
	if abs, err := filepath.Abs(mp); err == nil {
		mp = filepath.Clean(abs)
	}
	if err := os.MkdirAll(mp, 0o755); err != nil {
		return fmt.Errorf("创建挂载目录 %s 失败: %w", mp, err)
	}

	core, provider, diskCache, roots, err := initRemoteMountCore(ctx, opts)
	if err != nil {
		return err
	}
	defer provider.Close()
	defer diskCache.Close()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("启动本地回环 NFSv3 服务失败: %w", err)
	}
	tcpAddr := ln.Addr().(*net.TCPAddr)
	handler := newLocalNFSHandler(core)
	srvErrCh := make(chan error, 1)
	go func() {
		srvErrCh <- nfs.Serve(ln, handler)
	}()
	defer func() {
		_ = ln.Close()
	}()

	mountOpts := fmt.Sprintf("locallocks,tcp,noresvport,vers=3,port=%d,mountport=%d", tcpAddr.Port, tcpAddr.Port)
	if opts.ReadOnly {
		mountOpts += ",rdonly"
	}
	mountCmd := exec.CommandContext(ctx, "mount_nfs", "-o", mountOpts, "127.0.0.1:/", mp)
	out, mErr := mountCmd.CombinedOutput()
	if mErr != nil {
		msg := strings.Join(strings.Fields(string(out)), " ")
		if msg == "" {
			msg = mErr.Error()
		}
		return fmt.Errorf("mount_nfs 挂载 %s 失败: %s（若提示权限不足，请尝试使用 `sudo ldq mount ...` 或检查目录归属）", mp, msg)
	}

	if opts.OnReady != nil {
		var drives []string
		for _, d := range core.mapper.DriveEntriesFromRoots(roots) {
			drives = append(drives, d.Name)
		}
		opts.OnReady(ForegroundMountReadyInfo{
			PeerName:   core.peerName,
			MountPoint: mp,
			RemoteOS:   roots.OS,
			RemoteRoot: core.mapper.DisplayRoot(),
			Backend:    "nfsv3",
			ReadOnly:   opts.ReadOnly,
			Drives:     drives,
		})
	}

	select {
	case <-ctx.Done():
		if opts.OnUnmounting != nil {
			opts.OnUnmounting()
		}
		lazy := unmountMacOSPath(mp)
		if opts.OnUnmounted != nil {
			opts.OnUnmounted(lazy)
		}
		return nil
	case sErr := <-srvErrCh:
		_ = unmountMacOSPath(mp)
		if sErr != nil && !errors.Is(sErr, net.ErrClosed) {
			return sErr
		}
		return nil
	}
}
