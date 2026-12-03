//go:build !windows && !android

package tunnel

import "context"

func (h *HostService) startInternalPipeServer(ctx context.Context) (func(), error) {
	if !h.cfg.EnableHostPipe {
		return func() {}, nil
	}
	return StartControlPipeServer(ctx, HostControlPipeName, h)
}
