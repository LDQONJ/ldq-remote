package tunnel

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const DefaultFreeP2PNodesURL = "https://p2p-nodes.pages.dev/free-p2p-nodes.json"

const MaxFreeP2PManifestBytes = 1 << 20 // 1 MiB safety limit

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

// GenerateRandomToken returns a cryptographically random 32-character lowercase hex secret.
func GenerateRandomToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d-%d", time.Now().UnixNano(), os.Getpid())))
	return hex.EncodeToString(sum[:16])
}
