//go:build !windows && (!linux || android)

package tunnel

// QueryVideoEncoderCapabilities reports that manual host encoder selection is only exposed on Windows and Linux.
func QueryVideoEncoderCapabilities(extraDirs ...string) VideoEncoderCapabilities {
	return VideoEncoderCapabilities{
		Supported: false,
	}
}
