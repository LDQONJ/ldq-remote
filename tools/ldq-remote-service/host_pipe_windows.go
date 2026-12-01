//go:build windows

package tunnel

import "context"

func (h *HostService) startInternalPipeServer(ctx context.Context) (func(), error) {
	if !h.cfg.EnableHostPipe && h.cfg.StopEventHandle == 0 {
		return func() {}, nil
	}
	return StartControlPipeServerWithSDDL(ctx, HostControlPipeName, systemAdminOnlyPipeSDDL, h)
}
