package tunnel

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

const DefaultFreeP2PNodesURL = "https://p2p-nodes.pages.dev/free-p2p-nodes.json"

const MaxFreeP2PManifestBytes = 1 << 20 // 1 MiB safety limit

const (
	FreeP2PAutoSyncBaseInterval  = 10 * time.Minute
	FreeP2PAutoSyncMaxJitter     = 2 * time.Minute
	FreeP2PAutoSyncStartupBase   = 30 * time.Second
	FreeP2PAutoSyncStartupJitter = 45 * time.Second
)

// FreeP2PNodeSpec describes a single managed free P2P node in the cloud manifest JSON.
type FreeP2PNodeSpec struct {
	PresetKey string `json:"presetKey"`
	Name      string `json:"name"`
	Addr      string `json:"addr"`
	Token     string `json:"token,omitempty"`
	P2POnly   *bool  `json:"p2pOnly,omitempty"`
	Enabled   *bool  `json:"enabled,omitempty"`
}

// FreeP2PNodesManifest is the remote JSON schema fetched when syncing LDQ free P2P nodes.
type FreeP2PNodesManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	UpdatedAt     string            `json:"updatedAt,omitempty"`
	Nodes         []FreeP2PNodeSpec `json:"nodes"`
}

// NormalizedFreeP2PNode is a validated and deduplicated node entry extracted from the cloud manifest.
type NormalizedFreeP2PNode struct {
	PresetKey string
	Name      string
	Addr      string
	AddrKey   string
	Token     string
	P2POnly   bool
}

// EffectiveFreeP2PNodesURL returns the cloud free P2P manifest URL after checking overrides and environment variables.
func EffectiveFreeP2PNodesURL(explicitURL string) string {
	if u := strings.TrimSpace(explicitURL); u != "" {
		return u
	}
	if envURL := strings.TrimSpace(os.Getenv("LDQ_FREE_P2P_NODES_URL")); envURL != "" {
		return envURL
	}
	return DefaultFreeP2PNodesURL
}

// CanonicalRelayAddrKey normalizes a relay endpoint spec to its primary lowercase host:port key.
func CanonicalRelayAddrKey(rawAddr string, defaultPort int) string {
	merged := MergeJNIServerAddr(strings.TrimSpace(rawAddr), defaultPort)
	if merged == "" {
		return ""
	}
	if idx := strings.IndexByte(merged, ','); idx >= 0 {
		merged = merged[:idx]
	}
	return strings.ToLower(strings.TrimSpace(merged))
}

// ParseFreeP2PNodesManifest validates, deduplicates, and normalizes the JSON free P2P node manifest.
func ParseFreeP2PNodesManifest(raw []byte) ([]NormalizedFreeP2PNode, string, error) {
	var manifest FreeP2PNodesManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, "", fmt.Errorf("解析免费 P2P 节点清单失败: %w", err)
	}
	if manifest.SchemaVersion != 0 && manifest.SchemaVersion != 1 {
		return nil, "", fmt.Errorf("不支持的免费 P2P 节点清单版本: %d", manifest.SchemaVersion)
	}

	enabled := make([]NormalizedFreeP2PNode, 0, len(manifest.Nodes))
	disabledCount := 0
	seenKeys := make(map[string]bool, len(manifest.Nodes))
	seenAddrs := make(map[string]bool, len(manifest.Nodes))

	for _, item := range manifest.Nodes {
		isEnabled := item.Enabled == nil || *item.Enabled
		presetKey := strings.TrimSpace(item.PresetKey)
		if !isEnabled {
			if presetKey != "" {
				disabledCount++
			}
			continue
		}
		cleanAddr := strings.TrimSpace(item.Addr)
		addrKey := CanonicalRelayAddrKey(cleanAddr, 34880)
		if addrKey == "" {
			continue
		}
		if presetKey == "" {
			presetKey = "addr:" + addrKey
		}
		if seenKeys[presetKey] || seenAddrs[addrKey] {
			continue
		}
		seenKeys[presetKey] = true
		seenAddrs[addrKey] = true

		cleanName := strings.TrimSpace(item.Name)
		if cleanName == "" {
			cleanName = "LDQ 免费 P2P 节点"
		}
		p2pOnly := item.P2POnly == nil || *item.P2POnly
		enabled = append(enabled, NormalizedFreeP2PNode{
			PresetKey: presetKey,
			Name:      cleanName,
			Addr:      cleanAddr,
			AddrKey:   addrKey,
			Token:     strings.TrimSpace(item.Token),
			P2POnly:   p2pOnly,
		})
	}

	if len(enabled) == 0 && disabledCount == 0 {
		return nil, "", errors.New("云端免费 P2P 节点清单为空或未包含有效节点")
	}
	return enabled, strings.TrimSpace(manifest.UpdatedAt), nil
}

// FetchFreeP2PNodesManifest downloads and parses the cloud free P2P node manifest.
func FetchFreeP2PNodesManifest(ctx context.Context, rawURL string, httpClient *http.Client, userAgent string) ([]NormalizedFreeP2PNode, string, error) {
	targetURL := EffectiveFreeP2PNodesURL(rawURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", err
	}
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		ua = "ldq-remote-service"
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")

	client := httpClient
	if client == nil {
		timeout := 10 * time.Second
		if dl, ok := ctx.Deadline(); ok {
			if rem := time.Until(dl); rem > 0 {
				timeout = rem
			}
		}
		client = &http.Client{Timeout: timeout}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("HTTP %d (%s)", resp.StatusCode, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxFreeP2PManifestBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(body) > MaxFreeP2PManifestBytes {
		return nil, "", fmt.Errorf("响应体超过最大限制 (%d 字节)", MaxFreeP2PManifestBytes)
	}
	return ParseFreeP2PNodesManifest(body)
}

// FreeP2PNodesToRelayServerEntries converts normalized cloud free P2P nodes into service RelayServerEntry items.
func FreeP2PNodesToRelayServerEntries(nodes []NormalizedFreeP2PNode) []RelayServerEntry {
	if len(nodes) == 0 {
		return nil
	}
	raw := make([]RelayServerEntry, 0, len(nodes))
	for _, n := range nodes {
		raw = append(raw, RelayServerEntry{
			Name:      n.Name,
			Addr:      n.Addr,
			Token:     n.Token,
			PresetKey: n.PresetKey,
			P2POnly:   n.P2POnly,
		})
	}
	return NormalizeRelayServerEntries(raw, 34880)
}

// IsLegacyFreeP2PDisplayName reports whether a relay entry display name matches legacy LDQ free P2P naming.
func IsLegacyFreeP2PDisplayName(name string) bool {
	compact := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(name), " ", ""), "　", ""))
	return strings.HasPrefix(compact, "ldq免费p2p")
}

// IsLegacyFreeP2PRelayEntry reports whether an un-keyed relay entry looks like a legacy managed free P2P node.
func IsLegacyFreeP2PRelayEntry(e RelayServerEntry) bool {
	// Self-hosted relays can also be P2P-only.
	return strings.TrimSpace(e.PresetKey) == "" && IsLegacyFreeP2PDisplayName(e.Name)
}

// IsFreeP2PRelayServerEntry reports whether a relay server entry belongs to the managed LDQ free P2P node set.
func IsFreeP2PRelayServerEntry(e RelayServerEntry) bool {
	return strings.TrimSpace(e.PresetKey) != "" || IsLegacyFreeP2PRelayEntry(e)
}

// HasFreeP2PRelayServerEntries reports whether any entry in the slice is a managed free P2P node.
func HasFreeP2PRelayServerEntries(entries []RelayServerEntry) bool {
	for _, e := range entries {
		if IsFreeP2PRelayServerEntry(e) {
			return true
		}
	}
	return false
}

// RelayServerEntriesEqual reports whether two normalized relay server slices are identical in order and content.
func RelayServerEntriesEqual(a, b []RelayServerEntry) bool {
	na := NormalizeRelayServerEntries(a, 34880)
	nb := NormalizeRelayServerEntries(b, 34880)
	if len(na) != len(nb) {
		return false
	}
	for i := range na {
		if CanonicalRelayAddrKey(na[i].Addr, 34880) != CanonicalRelayAddrKey(nb[i].Addr, 34880) ||
			strings.TrimSpace(na[i].Name) != strings.TrimSpace(nb[i].Name) ||
			na[i].Token != nb[i].Token ||
			strings.TrimSpace(na[i].PresetKey) != strings.TrimSpace(nb[i].PresetKey) ||
			na[i].P2POnly != nb[i].P2POnly {
			return false
		}
	}
	return true
}

// MergeFreeP2PIntoRelayEntries replaces managed free P2P entries inside current with enabledNodes
// while preserving all user-defined relay servers and their tokens. If current does not contain
// any managed free P2P entry (or if merging would leave the list empty), current is returned unchanged.
func MergeFreeP2PIntoRelayEntries(current []RelayServerEntry, enabledNodes []NormalizedFreeP2PNode) ([]RelayServerEntry, bool) {
	normCur := NormalizeRelayServerEntries(current, 34880)
	if !HasFreeP2PRelayServerEntries(normCur) {
		return normCur, false
	}
	freeEntries := FreeP2PNodesToRelayServerEntries(enabledNodes)
	freeKeys := make(map[string]bool, len(freeEntries))
	for _, fe := range freeEntries {
		if k := CanonicalRelayAddrKey(fe.Addr, 34880); k != "" {
			freeKeys[k] = true
		}
	}
	next := make([]RelayServerEntry, 0, len(normCur)+len(freeEntries))
	inserted := false
	for _, e := range normCur {
		if IsFreeP2PRelayServerEntry(e) {
			if !inserted {
				next = append(next, freeEntries...)
				inserted = true
			}
			continue
		}
		if k := CanonicalRelayAddrKey(e.Addr, 34880); k != "" && freeKeys[k] {
			if !inserted {
				next = append(next, freeEntries...)
				inserted = true
			}
			continue
		}
		next = append(next, e)
	}
	if !inserted && len(freeEntries) > 0 {
		next = append(next, freeEntries...)
	}
	next = NormalizeRelayServerEntries(next, 34880)
	if len(next) == 0 {
		return normCur, false
	}
	if RelayServerEntriesEqual(normCur, next) {
		return normCur, false
	}
	return next, true
}

// ApplyRelayServersToServiceConfig writes nextRelays into cfg and returns the normalized ServiceConfig.
func ApplyRelayServersToServiceConfig(cfg ServiceConfig, nextRelays []RelayServerEntry) (ServiceConfig, error) {
	normRelays := NormalizeRelayServerEntries(nextRelays, 34880)
	if len(normRelays) == 0 {
		return ServiceConfig{}, errors.New("节点列表不能为空")
	}
	cfg.RelayServers = normRelays
	cfg.ServerAddr = RelayServerAddrsString(normRelays, 34880)
	if commonTok, ok := uniformRelayServerToken(normRelays); ok {
		cfg.ServerToken = commonTok
	} else {
		cfg.ServerToken = ""
	}
	return cfg.Normalized()
}

// NextFreeP2PAutoSyncDelay returns base plus a uniform random jitter in [0, maxJitter].
func NextFreeP2PAutoSyncDelay(base, maxJitter time.Duration) time.Duration {
	if base < 0 {
		base = 0
	}
	if maxJitter <= 0 {
		return base
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return base
	}
	n := binary.LittleEndian.Uint64(b[:]) % uint64(maxJitter+1)
	return base + time.Duration(n)
}

// ServiceFreeP2PSyncOptions configures periodic background free P2P node syncing inside host services.
type ServiceFreeP2PSyncOptions struct {
	ManifestURL  string
	InitialDelay time.Duration
	BaseInterval time.Duration
	MaxJitter    time.Duration
	HTTPClient   *http.Client
	UserAgent    string
	GetConfig    func() (ServiceConfig, string)
	ApplyRelays  func(ctx context.Context, next []RelayServerEntry, updatedAt string) error
}

func runServiceFreeP2PAutoSyncOnce(ctx context.Context, opts ServiceFreeP2PSyncOptions) (bool, bool, error) {
	if opts.GetConfig == nil || opts.ApplyRelays == nil {
		return false, false, nil
	}
	curCfg, _ := opts.GetConfig()
	eff := ResolveEffectiveRelayEntries(curCfg.RelayServers, curCfg.ServerAddr, curCfg.ServerToken, curCfg.Token, 34880)
	if !HasFreeP2PRelayServerEntries(eff) {
		return false, false, nil
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	nodes, updatedAt, err := FetchFreeP2PNodesManifest(fetchCtx, opts.ManifestURL, opts.HTTPClient, opts.UserAgent)
	if err != nil {
		return true, false, err
	}
	next, changed := MergeFreeP2PIntoRelayEntries(eff, nodes)
	if !changed {
		return true, false, nil
	}
	if err := opts.ApplyRelays(ctx, next, updatedAt); err != nil {
		return true, false, err
	}
	return true, true, nil
}

// RunServiceFreeP2PAutoSyncLoop periodically refreshes managed free P2P nodes whenever the
// host service currently enables at least one free P2P node, hot-applying updates without
// restarting the HostService or disrupting active sessions.
func RunServiceFreeP2PAutoSyncLoop(ctx context.Context, opts ServiceFreeP2PSyncOptions) {
	if opts.BaseInterval <= 0 {
		opts.BaseInterval = FreeP2PAutoSyncBaseInterval
	}
	if opts.MaxJitter <= 0 {
		opts.MaxJitter = FreeP2PAutoSyncMaxJitter
	}
	first := true
	for {
		var delay time.Duration
		if first {
			first = false
			if opts.InitialDelay > 0 {
				delay = opts.InitialDelay
			} else {
				delay = NextFreeP2PAutoSyncDelay(FreeP2PAutoSyncStartupBase, FreeP2PAutoSyncStartupJitter)
			}
		} else {
			delay = NextFreeP2PAutoSyncDelay(opts.BaseInterval, opts.MaxJitter)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		ran, applied, err := runServiceFreeP2PAutoSyncOnce(ctx, opts)
		if !ran {
			continue
		}
		if err != nil {
			log.Printf("[service] ⚠️ 免费 P2P 节点自动同步失败: %v", err)
			continue
		}
		if applied {
			log.Printf("[service] ⚡ 后台已自动同步并无缝热更新免费 P2P 节点")
		}
	}
}

// GenerateRandomToken returns a cryptographically random 32-character lowercase hex secret.
func GenerateRandomToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d-%d", time.Now().UnixNano(), os.Getpid())))
	return hex.EncodeToString(sum[:16])
}
