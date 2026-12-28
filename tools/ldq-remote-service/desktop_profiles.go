package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const DesktopClientProfilesFileName = "client_profiles.json"

type ControllerProfileSource string

const (
	ControllerSourceDesktop  ControllerProfileSource = "desktop"
	ControllerSourceHeadless ControllerProfileSource = "headless"
)

var desktopProfilesFileMu sync.Mutex

func DesktopClientProfilesFilePath(stateDir string) string {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = DefaultStateDir()
	}
	return filepath.Join(dir, DesktopClientProfilesFileName)
}

func isDirWritableByCurrentUser(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".ldq-write-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func isProgramDataSubpath(dir string) bool {
	progData := strings.TrimSpace(os.Getenv("ProgramData"))
	if progData == "" || strings.TrimSpace(dir) == "" {
		return false
	}
	cleanProg := strings.ToLower(filepath.Clean(progData))
	cleanDir := strings.ToLower(filepath.Clean(dir))
	return cleanDir == cleanProg || strings.HasPrefix(cleanDir, cleanProg+string(filepath.Separator))
}

func desktopProfileFileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// ResolveDesktopClientStateDir resolves the directory containing the desktop GUI's
// client_profiles.json and client_identity.json, mirroring App.resolveClientStateDir().
func ResolveDesktopClientStateDir() string {
	if envDir := strings.TrimSpace(os.Getenv("LDQ_STATE_DIR")); envDir != "" {
		if abs, err := filepath.Abs(envDir); err == nil {
			return abs
		}
		return envDir
	}
	userDir := DefaultStateDir()
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if resp, err := CallControlPipe(ctx, StatusPipeName, PipeRequest{Action: PipeActionGetStatus}); err == nil && resp.OK && resp.Status != nil {
		svcDir := strings.TrimSpace(resp.Status.StateDir)
		if svcDir != "" && !resp.Status.Config.Headless && !isProgramDataSubpath(svcDir) {
			if runtime.GOOS != "linux" || filepath.Clean(svcDir) != filepath.Clean(LinuxSystemStateDir) {
				if isDirWritableByCurrentUser(svcDir) {
					return svcDir
				}
			}
		}
	}
	return userDir
}

// ChooseControllerProfileSource selects whether the CLI operates on desktop client_profiles.json
// or headless headless_peers.json.
func ChooseControllerProfileSource(
	goos string,
	explicitStoreEnv string,
	desktopProfilesExists bool,
	headlessPeersExists bool,
	serviceIsHeadless bool,
	isLinuxRoot bool,
) ControllerProfileSource {
	switch strings.ToLower(strings.TrimSpace(explicitStoreEnv)) {
	case "desktop", "client", "gui":
		return ControllerSourceDesktop
	case "headless", "server":
		return ControllerSourceHeadless
	}
	if serviceIsHeadless {
		return ControllerSourceHeadless
	}
	if desktopProfilesExists {
		return ControllerSourceDesktop
	}
	if headlessPeersExists {
		return ControllerSourceHeadless
	}
	if strings.EqualFold(goos, "linux") && isLinuxRoot {
		return ControllerSourceHeadless
	}
	return ControllerSourceDesktop
}

func decodeRawStringField(obj map[string]json.RawMessage, key string) string {
	raw, ok := obj[key]
	if !ok || len(raw) == 0 {
		return ""
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return ""
	}
	return v
}

func decodeRawBoolField(obj map[string]json.RawMessage, key string, fallback bool) bool {
	raw, ok := obj[key]
	if !ok || len(raw) == 0 {
		return fallback
	}
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return fallback
	}
	return v
}

func decodeRawIntField(obj map[string]json.RawMessage, key string) int {
	raw, ok := obj[key]
	if !ok || len(raw) == 0 {
		return 0
	}
	var v int
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0
	}
	return v
}

func decodeRawInt64Field(obj map[string]json.RawMessage, key string) int64 {
	raw, ok := obj[key]
	if !ok || len(raw) == 0 {
		return 0
	}
	var v int64
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0
	}
	return v
}

func setRawJSONField(obj map[string]json.RawMessage, key string, val any) error {
	b, err := json.Marshal(val)
	if err != nil {
		return err
	}
	obj[key] = b
	return nil
}

func desktopProfileRawToPeer(obj map[string]json.RawMessage, stateDir string) (HeadlessPeerProfile, error) {
	aggressivePunch := decodeRawBoolField(obj, "aggressivePunch", true)
	rawPunch := decodeRawStringField(obj, "punchStrength")
	punchStrength := NormalizePunchStrength(rawPunch, aggressivePunch)

	rawMode := strings.ToUpper(strings.TrimSpace(decodeRawStringField(obj, "transportMode")))
	transportMode := "P2P_FIRST"
	switch rawMode {
	case "RELAY", "RELAY_ONLY":
		transportMode = "RELAY_ONLY"
	case "DIRECT_TCP":
		transportMode = "DIRECT_TCP"
	}

	var relays []RelayServerEntry
	if rawRelays, ok := obj["relayServers"]; ok && len(rawRelays) > 0 {
		_ = json.Unmarshal(rawRelays, &relays)
	}
	var overlayHints []string
	if rawHints, ok := obj["overlayHintIps"]; ok && len(rawHints) > 0 {
		_ = json.Unmarshal(rawHints, &overlayHints)
	}
	var portForwards []PortForwardRule
	if rawFwd, ok := obj["portForwards"]; ok && len(rawFwd) > 0 {
		_ = json.Unmarshal(rawFwd, &portForwards)
	}

	tunnelToken, _, err := UnprotectProfileSecretForStateDir(stateDir, decodeRawStringField(obj, "tunnelToken"))
	if err != nil {
		return HeadlessPeerProfile{}, fmt.Errorf("解密设备「%s」隧道密钥失败: %w", decodeRawStringField(obj, "name"), err)
	}
	serverToken, _, err := UnprotectProfileSecretForStateDir(stateDir, decodeRawStringField(obj, "tunnelServerToken"))
	if err != nil {
		return HeadlessPeerProfile{}, fmt.Errorf("解密设备「%s」信令密钥失败: %w", decodeRawStringField(obj, "name"), err)
	}
	for i := range relays {
		tok, _, rErr := UnprotectProfileSecretForStateDir(stateDir, relays[i].Token)
		if rErr != nil {
			return HeadlessPeerProfile{}, fmt.Errorf("解密设备「%s」节点密钥失败: %w", decodeRawStringField(obj, "name"), rErr)
		}
		relays[i].Token = tok
	}

	p := NormalizeHeadlessPeer(HeadlessPeerProfile{
		ID:                    decodeRawStringField(obj, "id"),
		Name:                  decodeRawStringField(obj, "name"),
		HostOS:                decodeRawStringField(obj, "hostOs"),
		HostHeadless:          decodeRawBoolField(obj, "hostHeadless", false),
		TransportMode:         transportMode,
		AutoSwitchRelay:       decodeRawBoolField(obj, "autoSwitchRelay", false),
		PunchStrength:         punchStrength,
		TunnelServer:          decodeRawStringField(obj, "tunnelServer"),
		RelayServers:          relays,
		TunnelPort:            decodeRawIntField(obj, "tunnelPort"),
		TunnelRoom:            decodeRawStringField(obj, "tunnelRoom"),
		TunnelToken:           tunnelToken,
		TunnelServerToken:     serverToken,
		PeerCertFingerprint:   decodeRawStringField(obj, "peerCertFingerprint"),
		PeerClientFingerprint: decodeRawStringField(obj, "peerClientFingerprint"),
		PeerPairedAtMs:        decodeRawInt64Field(obj, "peerPairedAtMs"),
		OverlayHintIPs:        overlayHints,
		PortForwards:          portForwards,
		UpdatedAtMs:           decodeRawInt64Field(obj, "updatedAtMs"),
	})
	if transportMode == "DIRECT_TCP" {
		p.TransportMode = "DIRECT_TCP"
	}
	return p, nil
}

// HasTunnelCredentials reports whether a peer profile can dial over an LDQ tunnel.
func (p HeadlessPeerProfile) HasTunnelCredentials() bool {
	if strings.EqualFold(strings.TrimSpace(p.TransportMode), "DIRECT_TCP") {
		return false
	}
	return strings.TrimSpace(p.TunnelRoom) != "" && strings.TrimSpace(p.TunnelToken) != ""
}

func loadDesktopClientRawUnlocked(stateDir string) ([]map[string]json.RawMessage, error) {
	path := DesktopClientProfilesFilePath(stateDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return nil, nil
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("解析 client_profiles.json 失败: %w", err)
	}
	return items, nil
}

func saveDesktopClientRawUnlocked(stateDir string, items []map[string]json.RawMessage) error {
	path := DesktopClientProfilesFilePath(stateDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if items == nil {
		items = []map[string]json.RawMessage{}
	}
	blob, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, blob, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// LoadDesktopClientPeers loads and decrypts saved remote hosts from the desktop GUI's
// client_profiles.json without modifying the file or losing GUI-specific fields.
func LoadDesktopClientPeers(stateDir string) ([]HeadlessPeerProfile, error) {
	desktopProfilesFileMu.Lock()
	defer desktopProfilesFileMu.Unlock()

	rawItems, err := loadDesktopClientRawUnlocked(stateDir)
	if err != nil {
		return nil, err
	}
	out := make([]HeadlessPeerProfile, 0, len(rawItems))
	for _, obj := range rawItems {
		peer, pErr := desktopProfileRawToPeer(obj, stateDir)
		if pErr != nil {
			return nil, pErr
		}
		out = append(out, peer)
	}
	return out, nil
}

// MutateDesktopClientProfile updates or deletes a single profile entry in client_profiles.json
// while preserving all untouched GUI fields verbatim (including DPAPI/AES-GCM ciphertexts).
func MutateDesktopClientProfile(
	stateDir string,
	selector string,
	fn func(obj map[string]json.RawMessage, peer HeadlessPeerProfile) (keep bool, changed bool, err error),
) ([]HeadlessPeerProfile, HeadlessPeerProfile, error) {
	desktopProfilesFileMu.Lock()
	defer desktopProfilesFileMu.Unlock()

	rawItems, err := loadDesktopClientRawUnlocked(stateDir)
	if err != nil {
		return nil, HeadlessPeerProfile{}, err
	}
	peers := make([]HeadlessPeerProfile, 0, len(rawItems))
	for _, obj := range rawItems {
		peer, pErr := desktopProfileRawToPeer(obj, stateDir)
		if pErr != nil {
			return nil, HeadlessPeerProfile{}, pErr
		}
		peers = append(peers, peer)
	}
	target, idx, rErr := ResolveHeadlessPeer(peers, selector)
	if rErr != nil {
		return nil, HeadlessPeerProfile{}, rErr
	}
	keep, changed, fErr := fn(rawItems[idx], target)
	if fErr != nil {
		return nil, HeadlessPeerProfile{}, fErr
	}
	if !changed {
		return peers, target, nil
	}
	if !keep {
		rawItems = append(rawItems[:idx], rawItems[idx+1:]...)
		peers = append(peers[:idx], peers[idx+1:]...)
	} else {
		updated, uErr := desktopProfileRawToPeer(rawItems[idx], stateDir)
		if uErr != nil {
			return nil, HeadlessPeerProfile{}, uErr
		}
		peers[idx] = updated
		target = updated
	}
	if err := saveDesktopClientRawUnlocked(stateDir, rawItems); err != nil {
		return nil, HeadlessPeerProfile{}, err
	}
	return peers, target, nil
}

// RenameDesktopClientProfile renames a profile in client_profiles.json, preserving all other fields.
func RenameDesktopClientProfile(stateDir, selector, newName string) (HeadlessPeerProfile, error) {
	clean := SanitizeDeviceName(newName)
	if clean == "" {
		return HeadlessPeerProfile{}, errors.New("新设备名称不能为空")
	}
	_, updated, err := MutateDesktopClientProfile(stateDir, selector, func(obj map[string]json.RawMessage, _ HeadlessPeerProfile) (bool, bool, error) {
		if err := setRawJSONField(obj, "name", clean); err != nil {
			return true, false, err
		}
		if err := setRawJSONField(obj, "updatedAtMs", time.Now().UnixMilli()); err != nil {
			return true, false, err
		}
		return true, true, nil
	})
	return updated, err
}

// SetDesktopClientTransport updates transportMode / autoSwitchRelay / punchStrength in client_profiles.json.
func SetDesktopClientTransport(
	stateDir string,
	selector string,
	transportMode string,
	autoSwitchRelay *bool,
	punchStrength string,
) (HeadlessPeerProfile, error) {
	_, updated, err := MutateDesktopClientProfile(stateDir, selector, func(obj map[string]json.RawMessage, _ HeadlessPeerProfile) (bool, bool, error) {
		if strings.TrimSpace(transportMode) != "" {
			if err := setRawJSONField(obj, "transportMode", normalizeHeadlessTransportMode(transportMode)); err != nil {
				return true, false, err
			}
		}
		if autoSwitchRelay != nil {
			if err := setRawJSONField(obj, "autoSwitchRelay", *autoSwitchRelay); err != nil {
				return true, false, err
			}
		}
		if strings.TrimSpace(punchStrength) != "" {
			normPunch := normalizeHeadlessPunchStrength(punchStrength)
			if err := setRawJSONField(obj, "punchStrength", normPunch); err != nil {
				return true, false, err
			}
			if err := setRawJSONField(obj, "aggressivePunch", normPunch != PunchStrengthNone && normPunch != PunchStrengthGentle); err != nil {
				return true, false, err
			}
			if err := setRawJSONField(obj, "punchStrengthUpdatedAtMs", time.Now().UnixMilli()); err != nil {
				return true, false, err
			}
		}
		if err := setRawJSONField(obj, "updatedAtMs", time.Now().UnixMilli()); err != nil {
			return true, false, err
		}
		return true, true, nil
	})
	return updated, err
}

// RemoveDesktopClientProfile deletes a profile from client_profiles.json and returns the removed peer.
func RemoveDesktopClientProfile(stateDir, selector string) (HeadlessPeerProfile, error) {
	_, removed, err := MutateDesktopClientProfile(stateDir, selector, func(_ map[string]json.RawMessage, _ HeadlessPeerProfile) (bool, bool, error) {
		return false, true, nil
	})
	return removed, err
}

// DesktopClientProfilesExist reports whether client_profiles.json exists in stateDir.
func DesktopClientProfilesExist(stateDir string) bool {
	return desktopProfileFileExists(DesktopClientProfilesFilePath(stateDir))
}

// HeadlessPeersExist reports whether headless_peers.json exists in stateDir.
func HeadlessPeersExist(stateDir string) bool {
	return desktopProfileFileExists(HeadlessPeersFilePath(stateDir))
}
