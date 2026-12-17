package tunnel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

type HardwareEncoderInfo struct {
	ID           string `json:"id"`
	Vendor       string `json:"vendor"`
	AdapterName  string `json:"adapterName"`
	EncoderName  string `json:"encoderName"`
	SupportsHEVC bool   `json:"supportsHevc"`
	SupportsH264 bool   `json:"supportsH264"`
}

type VideoEncoderCapabilities struct {
	Supported        bool                  `json:"supported"`
	Detected         bool                  `json:"detected"`
	CPUAvailable     bool                  `json:"cpuAvailable"`
	HardwareEncoders []HardwareEncoderInfo `json:"hardwareEncoders"`
}

// NormalizeVideoEncoder canonicalizes a host video encoder selection string.
// "" means hardware-preferred auto mode; "cpu" forces CPU H.264; "gpu:<vendor>" targets a specific GPU family.
func NormalizeVideoEncoder(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "auto", "hw", "hardware", "gpu":
		return ""
	case "cpu", "sw", "software":
		return "cpu"
	case "nvidia", "nvenc", "gpu:nvidia":
		return "gpu:nvidia"
	case "intel", "qsv", "quicksync", "gpu:intel":
		return "gpu:intel"
	case "amd", "amf", "radeon", "gpu:amd":
		return "gpu:amd"
	case "qualcomm", "adreno", "qcom", "gpu:qualcomm":
		return "gpu:qualcomm"
	}
	if strings.HasPrefix(s, "gpu:") {
		suffix := strings.TrimSpace(strings.TrimPrefix(s, "gpu:"))
		if len(suffix) >= 1 && len(suffix) <= 32 {
			valid := true
			for i := 0; i < len(suffix); i++ {
				c := suffix[i]
				if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
					valid = false
					break
				}
			}
			if valid {
				return "gpu:" + suffix
			}
		}
	}
	return ""
}

// NormalizeVideoCaptureMode canonicalizes a host screen capture pipeline preference.
// "" means DXGI smooth-first (ZeroCopy / CrossGPU); "gdi" offloads capture to GDI BitBlt to avoid main GPU usage.
func NormalizeVideoCaptureMode(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "gdi", "gdi_offload", "offload", "independent":
		return "gdi"
	default:
		return ""
	}
}

func parseVideoEncoderProbeJSON(raw []byte) (VideoEncoderCapabilities, error) {
	start := bytes.IndexByte(raw, '{')
	end := bytes.LastIndexByte(raw, '}')
	if start < 0 || end <= start {
		return VideoEncoderCapabilities{}, fmt.Errorf("missing JSON object in encoder probe output")
	}
	var decoded struct {
		CPUAvailable     bool                  `json:"cpuAvailable"`
		HardwareEncoders []HardwareEncoderInfo `json:"hardwareEncoders"`
	}
	if err := json.Unmarshal(raw[start:end+1], &decoded); err != nil {
		return VideoEncoderCapabilities{}, err
	}
	caps := VideoEncoderCapabilities{
		Supported:        true,
		Detected:         true,
		CPUAvailable:     decoded.CPUAvailable,
		HardwareEncoders: make([]HardwareEncoderInfo, 0, len(decoded.HardwareEncoders)),
	}
	seen := make(map[string]struct{}, len(decoded.HardwareEncoders))
	for _, hw := range decoded.HardwareEncoders {
		normID := NormalizeVideoEncoder(hw.ID)
		if normID == "" && hw.Vendor != "" {
			normID = NormalizeVideoEncoder("gpu:" + hw.Vendor)
		}
		if normID == "" || !strings.HasPrefix(normID, "gpu:") {
			continue
		}
		if _, exists := seen[normID]; exists {
			continue
		}
		seen[normID] = struct{}{}
		hw.ID = normID
		hw.Vendor = strings.TrimPrefix(normID, "gpu:")
		hw.AdapterName = strings.TrimSpace(hw.AdapterName)
		hw.EncoderName = strings.TrimSpace(hw.EncoderName)
		caps.HardwareEncoders = append(caps.HardwareEncoders, hw)
	}
	return caps, nil
}

func truncateEncoderLabelRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "|", " "), "\n", " "))
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes])
}

func encodeCtrlStatusEncoders(caps VideoEncoderCapabilities) (bool, []string) {
	if !caps.Detected {
		return false, nil
	}
	out := make([]string, 0, minInt(len(caps.HardwareEncoders), 4))
	for _, hw := range caps.HardwareEncoders {
		id := NormalizeVideoEncoder(hw.ID)
		if id == "" || !strings.HasPrefix(id, "gpu:") {
			continue
		}
		name := truncateEncoderLabelRunes(hw.AdapterName, 44)
		if name == "" {
			name = truncateEncoderLabelRunes(hw.EncoderName, 44)
		}
		if name != "" {
			out = append(out, id+"|"+name)
		} else {
			out = append(out, id)
		}
		if len(out) >= 4 {
			break
		}
	}
	return true, out
}

func decodeCtrlStatusEncoders(detected bool, entries []string, hostOS string) VideoEncoderCapabilities {
	if !detected {
		return VideoEncoderCapabilities{}
	}
	normOS := NormalizeHostOS(hostOS)
	caps := VideoEncoderCapabilities{
		Supported:        normOS == "" || normOS == "windows",
		Detected:         true,
		CPUAvailable:     true,
		HardwareEncoders: make([]HardwareEncoderInfo, 0, len(entries)),
	}
	seen := make(map[string]struct{}, len(entries))
	for _, raw := range entries {
		parts := strings.SplitN(strings.TrimSpace(raw), "|", 2)
		id := NormalizeVideoEncoder(parts[0])
		if id == "" || !strings.HasPrefix(id, "gpu:") {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		adapterName := ""
		if len(parts) == 2 {
			adapterName = strings.TrimSpace(parts[1])
		}
		caps.HardwareEncoders = append(caps.HardwareEncoders, HardwareEncoderInfo{
			ID:           id,
			Vendor:       strings.TrimPrefix(id, "gpu:"),
			AdapterName:  adapterName,
			SupportsHEVC: true,
			SupportsH264: true,
		})
	}
	return caps
}
