//go:build android && cgo

package main

/*
#include <jni.h>
#include <stdlib.h>

static const char* ldq_jni_get_utf(JNIEnv* env, jstring s) {
    if (!s) return NULL;
    return (*env)->GetStringUTFChars(env, s, NULL);
}
static void ldq_jni_release_utf(JNIEnv* env, jstring s, const char* c) {
    if (s && c) (*env)->ReleaseStringUTFChars(env, s, c);
}
static jstring ldq_jni_new_utf(JNIEnv* env, const char* c) {
    return (*env)->NewStringUTF(env, c ? c : "");
}
*/
import "C"
import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	tunnel "com.ldq/ldq-tunnel"
)

type jniStartRequest struct {
	ServerHost            string                    `json:"serverHost"`
	ServerPort            int                       `json:"serverPort"`
	RelayServers          []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	Room                  string                    `json:"room"`
	Token              string `json:"token"`
	ServerToken        string `json:"serverToken"`
	Mode                  string                   `json:"mode"` // "p2p" | "relay"
	PreferredRoute        string                   `json:"preferredRoute,omitempty"`
	PreferredAddr         string                   `json:"preferredAddr,omitempty"`
	AllowRelayFallback    bool                     `json:"allowRelayFallback"`
	AutoSwitchRelay       *bool                    `json:"autoSwitchRelay,omitempty"`
	AggressivePunch       *bool                    `json:"aggressivePunch,omitempty"`
	PunchStrength            string `json:"punchStrength,omitempty"`
	PunchStrengthUpdatedAtMs int64  `json:"punchStrengthUpdatedAtMs,omitempty"`
	IdlePrewarmMode          string `json:"idlePrewarmMode,omitempty"`
	MeteredNetwork        bool                     `json:"meteredNetwork,omitempty"`
	IdleStandby           bool                     `json:"idleStandby,omitempty"`
	PunchTimeoutMs        int    `json:"punchTimeoutMs"`
	DialTimeoutMs         int    `json:"dialTimeoutMs,omitempty"`
	MaxTotalTimeoutMs     int    `json:"maxTotalTimeoutMs,omitempty"`
	SkipUnreachableRelays bool                     `json:"skipUnreachableRelays,omitempty"`
	IdentityDir           string                   `json:"identityDir"`
	PeerFingerprint       string                   `json:"peerFingerprint"`
	DeviceName              string                   `json:"deviceName,omitempty"`
	DeviceType              string                   `json:"deviceType,omitempty"`
	OverlayHintIPs          []string                 `json:"overlayHintIps,omitempty"`
	DisableOverlayDiscovery bool                     `json:"disableOverlayDiscovery,omitempty"`
	PortForwards            []tunnel.PortForwardRule `json:"portForwards,omitempty"`
}

type jniStartResponse struct {
	Ok               bool     `json:"ok"`
	Handle           int64    `json:"handle,omitempty"`
	LocalPort        int      `json:"localPort,omitempty"`
	LocalStreamPort  int      `json:"localStreamPort,omitempty"`
	Mode             string   `json:"mode,omitempty"`
	ModeLabel        string   `json:"modeLabel,omitempty"`
	ActiveRoute      string   `json:"activeRoute,omitempty"`
	ActiveAddr       string   `json:"activeAddr,omitempty"`
	ActiveFamily     string   `json:"activeFamily,omitempty"`
	RemoteAddr       string   `json:"remoteAddr,omitempty"`
	ObservedPublic   string   `json:"observedPublic,omitempty"`
	PeerPublic       string   `json:"peerPublic,omitempty"`
	LocalFingerprint string                    `json:"localFingerprint,omitempty"`
	PeerFingerprint  string                    `json:"peerFingerprint,omitempty"`
	PeerHostOS       string                    `json:"peerHostOs,omitempty"`
	PeerHeadless     bool                      `json:"peerHeadless,omitempty"`
	PeerScreenWidth  int                       `json:"peerScreenWidth,omitempty"`
	PeerScreenHeight int                       `json:"peerScreenHeight,omitempty"`
	ServerAddrs      []string                  `json:"serverAddrs,omitempty"`
	RelayServers     []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	OverlayIPs       []string                  `json:"overlayIps,omitempty"`
	RelayDisabled    bool                      `json:"relayDisabled,omitempty"`
	Error            string                    `json:"error,omitempty"`
}

type jniFingerprintResponse struct {
	Ok          bool   `json:"ok"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Error       string `json:"error,omitempty"`
}

type jniPairRequest struct {
	IdentityDir        string                    `json:"identityDir"`
	DeviceName         string                    `json:"deviceName"`
	DeviceType         string                    `json:"deviceType,omitempty"`
	QRURI              string                    `json:"qrUri,omitempty"`
	PinCode            string                    `json:"pinCode,omitempty"`
	ServerHost         string                    `json:"serverHost,omitempty"`
	ServerPort         int                       `json:"serverPort,omitempty"`
	RelayServers       []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	ServerToken        string                    `json:"serverToken,omitempty"`
	TimeoutMs          int                       `json:"timeoutMs,omitempty"`
	HostStateDir       string                    `json:"hostStateDir,omitempty"`
	HostName           string                    `json:"hostName,omitempty"`
	HostRoom           string                    `json:"hostRoom,omitempty"`
	HostToken          string                    `json:"hostToken,omitempty"`
	HostServerHost     string                    `json:"hostServerHost,omitempty"`
	HostServerPort     int                       `json:"hostServerPort,omitempty"`
	HostRelayServers   []tunnel.RelayServerEntry `json:"hostRelayServers,omitempty"`
	HostServerToken    string                    `json:"hostServerToken,omitempty"`
	HostScreenWidth    int                       `json:"hostScreenWidth,omitempty"`
	HostScreenHeight        int                       `json:"hostScreenHeight,omitempty"`
	AllowPeerControlMe      bool                      `json:"allowPeerControlMe,omitempty"`
	PeerHintIPs             []string                  `json:"peerHintIps,omitempty"`
	DisableOverlayDiscovery bool                      `json:"disableOverlayDiscovery,omitempty"`
}

type jniPairResponse struct {
	Ok                    bool                      `json:"ok"`
	HostName              string                    `json:"hostName,omitempty"`
	HostFingerprint       string                    `json:"hostFingerprint,omitempty"`
	HostClientFingerprint string                    `json:"hostClientFingerprint,omitempty"`
	AllowPeerControlMe    bool                      `json:"allowPeerControlMe,omitempty"`
	LocalFP               string                    `json:"localFingerprint,omitempty"`
	ServerHost            string                    `json:"serverHost,omitempty"`
	ServerPort            int                       `json:"serverPort,omitempty"`
	ServerAddrs           []string                  `json:"serverAddrs,omitempty"`
	RelayServers          []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	Room                  string                    `json:"room,omitempty"`
	Token                 string                    `json:"token,omitempty"`
	ServerToken           string                    `json:"serverToken,omitempty"`
	TargetPort            int                       `json:"targetPort,omitempty"`
	StreamPort            int                       `json:"streamPort,omitempty"`
	WallpaperBase64       string                    `json:"wallpaperBase64,omitempty"`
	WallpaperHash         string                    `json:"wallpaperHash,omitempty"`
	HostOS                string                           `json:"hostOs,omitempty"`
	Headless              bool                             `json:"headless,omitempty"`
	ScreenWidth           int                              `json:"screenWidth,omitempty"`
	ScreenHeight          int                              `json:"screenHeight,omitempty"`
	VideoEncoders         *tunnel.VideoEncoderCapabilities `json:"videoEncoders,omitempty"`
	PairedAtMs            int64                            `json:"pairedAtMs,omitempty"`
	OverlayIPs            []string                  `json:"overlayIps,omitempty"`
	Error                 string                    `json:"error,omitempty"`
}

type jniProbeHostsRequest struct {
	TimeoutMs int                      `json:"timeoutMs,omitempty"`
	Targets   []tunnel.HostProbeTarget `json:"targets"`
}

type jniProbeHostsResponse struct {
	Ok      bool                     `json:"ok"`
	Results []tunnel.HostProbeResult `json:"results,omitempty"`
	Error   string                   `json:"error,omitempty"`
}

type jniFetchWallpaperRequest struct {
	ServerHost      string                    `json:"serverHost"`
	ServerPort      int                       `json:"serverPort"`
	RelayServers    []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	Room            string                    `json:"room"`
	Token           string `json:"token"`
	ServerToken     string `json:"serverToken,omitempty"`
	Mode            string `json:"mode,omitempty"`
	IdentityDir     string `json:"identityDir"`
	PeerFingerprint string `json:"peerFingerprint,omitempty"`
	AggressivePunch *bool  `json:"aggressivePunch,omitempty"`
	KnownHash       string `json:"knownHash,omitempty"`
	TimeoutMs       int    `json:"timeoutMs,omitempty"`
}

type jniFetchWallpaperResponse struct {
	Ok              bool   `json:"ok"`
	Unchanged       bool   `json:"unchanged,omitempty"`
	Hash            string `json:"hash,omitempty"`
	WallpaperBase64 string `json:"wallpaperBase64,omitempty"`
	Error           string `json:"error,omitempty"`
}

var (
	handleSeq     atomic.Int64
	roomDialCoord = tunnel.NewRoomDialCoordinator()
)

func main() {}

func toJSONCString(env *C.JNIEnv, v any) C.jstring {
	b, _ := json.Marshal(v)
	cs := C.CString(string(b))
	defer C.free(unsafe.Pointer(cs))
	return C.ldq_jni_new_utf(env, cs)
}

func fromJString(env *C.JNIEnv, js C.jstring) string {
	cStr := C.ldq_jni_get_utf(env, js)
	if cStr == nil {
		return ""
	}
	defer C.ldq_jni_release_utf(env, js, cStr)
	return C.GoString(cStr)
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeGetLocalFingerprintJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeGetLocalFingerprintJson(env *C.JNIEnv, cls C.jclass, jdir C.jstring) C.jstring {
	dir := fromJString(env, jdir)
	if dir == "" {
		dir = tunnel.DefaultStateDir()
	}
	id, err := tunnel.LoadOrCreateIdentity(filepath.Join(dir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		return toJSONCString(env, jniFingerprintResponse{Ok: false, Error: err.Error()})
	}
	return toJSONCString(env, jniFingerprintResponse{Ok: true, Fingerprint: id.Fingerprint})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativePairHostJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativePairHostJson(env *C.JNIEnv, cls C.jclass, jreq C.jstring) C.jstring {
	reqJSON := fromJString(env, jreq)
	var req jniPairRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return toJSONCString(env, jniPairResponse{Ok: false, Error: "配对参数解析失败: " + err.Error()})
	}
	port := req.ServerPort
	if port <= 0 || port > 65535 {
		port = 34880
	}
	srvAddr := ""
	if req.ServerHost != "" {
		srvAddr = tunnel.MergeJNIServerAddr(req.ServerHost, port)
	}
	normRelays := tunnel.NormalizeRelayServerEntries(req.RelayServers, port)
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 18 * time.Second
	}
	hostStateDir, initiatorHost := buildAndroidInitiatorHostDescriptor(req)

	res, err := tunnel.PairHost(context.Background(), tunnel.PairHostRequest{
		IdentityDir:             req.IdentityDir,
		DeviceName:              req.DeviceName,
		DeviceType:              req.DeviceType,
		QRURI:                   req.QRURI,
		PinCode:                 req.PinCode,
		ServerAddr:              srvAddr,
		RelayServers:            normRelays,
		ServerToken:             req.ServerToken,
		InitiatorHost:           initiatorHost,
		AllowPeerControlMe:      req.AllowPeerControlMe,
		PeerHintIPs:             req.PeerHintIPs,
		DisableOverlayDiscovery: req.DisableOverlayDiscovery,
		Timeout:                 timeout,
	})
	if err != nil {
		return toJSONCString(env, jniPairResponse{Ok: false, Error: err.Error()})
	}
	if bClientFP := tunnel.NormalizeFingerprint(res.HostClientFingerprint); len(bClientFP) == 64 && hostStateDir != "" {
		store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(hostStateDir), nil)
		_ = store.PinOrUpdatePeer(
			bClientFP,
			res.HostName,
			inferAndroidPeerDeviceType(res.HostOS, res.HostName),
			res.HostFingerprint,
			req.AllowPeerControlMe,
		)
		syncAndroidHostsByStateDir(hostStateDir)
	}
	return toJSONCString(env, jniPairResponse{
		Ok:                    true,
		HostName:              res.HostName,
		HostFingerprint:       res.HostFingerprint,
		HostClientFingerprint: res.HostClientFingerprint,
		AllowPeerControlMe:    req.AllowPeerControlMe,
		LocalFP:               res.LocalFP,
		ServerHost:            res.ServerHost,
		ServerPort:            res.ServerPort,
		ServerAddrs:           res.ServerAddrs,
		RelayServers:          res.RelayServers,
		Room:                  res.Room,
		Token:                 res.Token,
		ServerToken:           res.ServerToken,
		TargetPort:            res.TargetPort,
		StreamPort:            res.StreamPort,
		WallpaperBase64:       res.WallpaperBase64,
		WallpaperHash:         res.WallpaperHash,
		HostOS:                res.HostOS,
		Headless:              res.Headless,
		ScreenWidth:           res.ScreenWidth,
		ScreenHeight:          res.ScreenHeight,
		VideoEncoders:         res.VideoEncoders,
		PairedAtMs:            res.PairedAtMs,
		OverlayIPs:            res.OverlayIPs,
	})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeProbeHostsJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeProbeHostsJson(env *C.JNIEnv, cls C.jclass, jreq C.jstring) C.jstring {
	reqJSON := fromJString(env, jreq)
	var req jniProbeHostsRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return toJSONCString(env, jniProbeHostsResponse{Ok: false, Error: "探测参数解析失败: " + err.Error()})
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 1600 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	results := tunnel.ProbeRemoteHosts(ctx, req.Targets)
	return toJSONCString(env, jniProbeHostsResponse{
		Ok:      true,
		Results: results,
	})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeFetchWallpaperJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeFetchWallpaperJson(env *C.JNIEnv, cls C.jclass, jreq C.jstring) C.jstring {
	reqJSON := fromJString(env, jreq)
	var req jniFetchWallpaperRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return toJSONCString(env, jniFetchWallpaperResponse{Ok: false, Error: "拉取参数解析失败: " + err.Error()})
	}
	mode := tunnel.ModeP2P
	if strings.EqualFold(strings.TrimSpace(req.Mode), tunnel.ModeRelay) || strings.EqualFold(strings.TrimSpace(req.Mode), "RELAY_ONLY") {
		mode = tunnel.ModeRelay
	}
	if strings.TrimSpace(req.ServerHost) == "" && len(req.RelayServers) == 0 && (mode == tunnel.ModeRelay || strings.TrimSpace(req.Token) == "") {
		return toJSONCString(env, jniFetchWallpaperResponse{Ok: false, Error: "未配置中转服务器地址"})
	}
	srvAddr := ""
	if strings.TrimSpace(req.ServerHost) != "" {
		port := req.ServerPort
		if port <= 0 || port > 65535 {
			port = 34880
		}
		srvAddr = tunnel.MergeJNIServerAddr(req.ServerHost, port)
	}
	aggPunch := mode == tunnel.ModeP2P && (req.AggressivePunch == nil || *req.AggressivePunch)
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 || (aggPunch && timeout < 15*time.Second) {
		// Allow multi-round aggressive hole punching + mTLS + wallpaper stream on P2P-only relays.
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if activeSess := findActiveSessionForRoom(req.Room); activeSess != nil {
		snap, unchanged, err := activeSess.FetchWallpaper(ctx, req.KnownHash)
		if err == nil {
			var b64 string
			if !unchanged && len(snap.JPEG) > 0 {
				b64 = base64.StdEncoding.EncodeToString(snap.JPEG)
			}
			return toJSONCString(env, jniFetchWallpaperResponse{
				Ok:              true,
				Unchanged:       unchanged,
				Hash:            snap.Hash,
				WallpaperBase64: b64,
			})
		}
	}

	dialCtx, finishSlot, acquired := roomDialCoord.Acquire(req.Room, ctx, false)
	if !acquired {
		return toJSONCString(env, jniFetchWallpaperResponse{Ok: false, Error: "连接拨号进行中，跳过并发壁纸拉取"})
	}
	defer finishSlot(false)

	snap, unchanged, err := tunnel.FetchRemoteWallpaper(dialCtx, tunnel.ClientConfig{
		ServerAddr:         srvAddr,
		RelayServers:       req.RelayServers,
		Room:               req.Room,
		Token:              req.Token,
		ServerToken:        req.ServerToken,
		Mode:               mode,
		AllowRelayFallback: true,
		AggressivePunch:    aggPunch,
		PunchTimeout:       1100 * time.Millisecond,
		IdentityDir:        req.IdentityDir,
		PeerFingerprint:    req.PeerFingerprint,
	}, req.KnownHash)
	if err != nil {
		return toJSONCString(env, jniFetchWallpaperResponse{Ok: false, Error: err.Error()})
	}
	var b64 string
	if !unchanged && len(snap.JPEG) > 0 {
		b64 = base64.StdEncoding.EncodeToString(snap.JPEG)
	}
	return toJSONCString(env, jniFetchWallpaperResponse{
		Ok:              true,
		Unchanged:       unchanged,
		Hash:            snap.Hash,
		WallpaperBase64: b64,
	})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeFetchSessionWallpaperJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeFetchSessionWallpaperJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jknownHash C.jstring) C.jstring {
	sess := lookupSessionByHandle(int64(jhandle))
	if sess == nil {
		return toJSONCString(env, jniFetchWallpaperResponse{Ok: false, Error: "tunnel stopped"})
	}
	knownHash := fromJString(env, jknownHash)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	snap, unchanged, err := sess.FetchWallpaper(ctx, knownHash)
	if err != nil {
		return toJSONCString(env, jniFetchWallpaperResponse{Ok: false, Error: err.Error()})
	}
	var b64 string
	if !unchanged && len(snap.JPEG) > 0 {
		b64 = base64.StdEncoding.EncodeToString(snap.JPEG)
	}
	return toJSONCString(env, jniFetchWallpaperResponse{
		Ok:              true,
		Unchanged:       unchanged,
		Hash:            snap.Hash,
		WallpaperBase64: b64,
	})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStartJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStartJson(env *C.JNIEnv, cls C.jclass, jcfg C.jstring) C.jstring {
	cfgJSON := fromJString(env, jcfg)

	var req jniStartRequest
	if err := json.Unmarshal([]byte(cfgJSON), &req); err != nil {
		return toJSONCString(env, jniStartResponse{Ok: false, Error: "参数解析失败: " + err.Error()})
	}
	isRelayMode := strings.EqualFold(strings.TrimSpace(req.Mode), tunnel.ModeRelay) || strings.EqualFold(strings.TrimSpace(req.Mode), "RELAY_ONLY")
	if strings.TrimSpace(req.ServerHost) == "" && len(req.RelayServers) == 0 && (isRelayMode || strings.TrimSpace(req.Token) == "") {
		return toJSONCString(env, jniStartResponse{Ok: false, Error: "未配置中转服务器地址"})
	}
	srvAddr := ""
	if strings.TrimSpace(req.ServerHost) != "" {
		if req.ServerPort <= 0 {
			req.ServerPort = 34880
		}
		srvAddr = tunnel.MergeJNIServerAddr(req.ServerHost, req.ServerPort)
	}
	if reusedHandle, reusedSess, reused := tryReuseSharedSlot(req); reused {
		st := reusedSess.Status()
		return toJSONCString(env, jniStartResponse{
			Ok:               true,
			Handle:           reusedHandle,
			LocalPort:        st.LocalPort,
			LocalStreamPort:  st.LocalStreamPort,
			Mode:             st.Mode,
			ModeLabel:        st.ModeLabel,
			ActiveRoute:      st.ActiveRoute,
			ActiveAddr:       st.ActiveAddr,
			ActiveFamily:     st.ActiveFamily,
			RemoteAddr:       st.RemoteAddr,
			ObservedPublic:   st.ObservedPublic,
			PeerPublic:       st.PeerPublic,
			LocalFingerprint: st.LocalFingerprint,
			PeerFingerprint:  st.PeerFingerprint,
			PeerHostOS:       st.PeerHostOS,
			PeerHeadless:     st.PeerHeadless,
			PeerScreenWidth:  st.PeerScreenWidth,
			PeerScreenHeight: st.PeerScreenHeight,
			ServerAddrs:      st.ServerAddrs,
			RelayServers:     st.RelayServers,
			OverlayIPs:       st.OverlayIPs,
			RelayDisabled:    st.RelayDisabled,
		})
	}

	timeout := time.Duration(req.PunchTimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 2800 * time.Millisecond
	}
	dialTimeout := time.Duration(req.DialTimeoutMs) * time.Millisecond
	maxTotalTimeout := time.Duration(req.MaxTotalTimeoutMs) * time.Millisecond
	if req.IdleStandby && maxTotalTimeout <= 0 {
		maxTotalTimeout = 18 * time.Second
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())
	dialCtx, finishDialSlot, acquired := roomDialCoord.Acquire(req.Room, baseCtx, !req.IdleStandby)
	if !acquired {
		baseCancel()
		return toJSONCString(env, jniStartResponse{Ok: false, Error: "拨号调度已取消"})
	}
	keepSessionCtx := false
	defer func() {
		finishDialSlot(keepSessionCtx)
		if !keepSessionCtx {
			baseCancel()
		}
	}()

	sess, err := tunnel.StartClient(dialCtx, tunnel.ClientConfig{
		ServerAddr:              srvAddr,
		RelayServers:            req.RelayServers,
		Room:                    req.Room,
		Token:                   req.Token,
		ServerToken:             req.ServerToken,
		Mode:                    req.Mode,
		PreferredRoute:          req.PreferredRoute,
		PreferredAddr:           req.PreferredAddr,
		AllowRelayFallback:      req.AllowRelayFallback,
		DisableAutoRelaySwitch:  req.AutoSwitchRelay != nil && !*req.AutoSwitchRelay,
		AggressivePunch:         req.AggressivePunch != nil && *req.AggressivePunch && req.Mode == tunnel.ModeP2P,
		PunchStrength:            req.PunchStrength,
		PunchStrengthUpdatedAtMs: req.PunchStrengthUpdatedAtMs,
		IdlePrewarmMode:          req.IdlePrewarmMode,
		MeteredNetwork:          req.MeteredNetwork,
		IdleStandby:             req.IdleStandby,
		DeferForwardHubAttach:   req.IdleStandby && len(req.PortForwards) == 0,
		PunchTimeout:            timeout,
		DialTimeout:             dialTimeout,
		MaxTotalTimeout:         maxTotalTimeout,
		SkipUnreachableRelays:   req.SkipUnreachableRelays,
		IdentityDir:             req.IdentityDir,
		PeerFingerprint:         req.PeerFingerprint,
		DeviceName:              req.DeviceName,
		DeviceType:              req.DeviceType,
		OverlayHintIPs:          req.OverlayHintIPs,
		DisableOverlayDiscovery: req.DisableOverlayDiscovery,
		PortForwardRules:        req.PortForwards,
	})
	if err != nil {
		return toJSONCString(env, jniStartResponse{Ok: false, Error: err.Error()})
	}
	// Detach dial slot before validating dialCtx so concurrent preempts cannot cancel a live session.
	finishDialSlot(true)
	if dialCtx.Err() != nil {
		_ = sess.Close()
		return toJSONCString(env, jniStartResponse{Ok: false, Error: "拨号已被新请求中断"})
	}
	keepSessionCtx = true

	h := registerNewSharedSlot(req, sess, baseCancel, req.IdleStandby)
	st := sess.Status()
	return toJSONCString(env, jniStartResponse{
		Ok:               true,
		Handle:           h,
		LocalPort:        st.LocalPort,
		LocalStreamPort:  st.LocalStreamPort,
		Mode:             st.Mode,
		ModeLabel:        st.ModeLabel,
		ActiveRoute:      st.ActiveRoute,
		ActiveAddr:       st.ActiveAddr,
		ActiveFamily:     st.ActiveFamily,
		RemoteAddr:       st.RemoteAddr,
		ObservedPublic:   st.ObservedPublic,
		PeerPublic:       st.PeerPublic,
		LocalFingerprint: st.LocalFingerprint,
		PeerFingerprint:  st.PeerFingerprint,
		PeerHostOS:       st.PeerHostOS,
		PeerHeadless:     st.PeerHeadless,
		PeerScreenWidth:  st.PeerScreenWidth,
		PeerScreenHeight: st.PeerScreenHeight,
		ServerAddrs:      st.ServerAddrs,
		RelayServers:     st.RelayServers,
		OverlayIPs:       st.OverlayIPs,
		RelayDisabled:    st.RelayDisabled,
	})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeGetStatusJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeGetStatusJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong) C.jstring {
	sess := lookupSessionByHandle(int64(jhandle))
	if sess == nil {
		return toJSONCString(env, tunnel.TunnelStatus{Connected: false, Error: "tunnel stopped"})
	}
	return toJSONCString(env, sess.Status())
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetAutoSwitchRelay
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetAutoSwitchRelay(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jenabled C.jboolean) {
	if sess := lookupSessionByHandle(int64(jhandle)); sess != nil {
		sess.SetAutoSwitchRelay(jenabled != 0)
	}
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetAggressivePunch
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetAggressivePunch(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jenabled C.jboolean) {
	if sess := lookupSessionByHandle(int64(jhandle)); sess != nil {
		sess.SetAggressivePunch(jenabled != 0)
	}
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetPunchStrength
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetPunchStrength(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jstrength C.jstring, jupdatedAtMs C.jlong) {
	if sess := lookupSessionByHandle(int64(jhandle)); sess != nil {
		sess.SetPunchStrengthWithTimestamp(fromJString(env, jstrength), int64(jupdatedAtMs))
		go sess.SyncPunchStrengthToPeer()
	}
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetRoomPunchStrength
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetRoomPunchStrength(env *C.JNIEnv, cls C.jclass, jroom C.jstring, jstrength C.jstring, jupdatedAtMs C.jlong) {
	setSharedRoomPunchStrength(fromJString(env, jroom), fromJString(env, jstrength), int64(jupdatedAtMs))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetIdleStandby
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetIdleStandby(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jidle C.jboolean) {
	if sess := lookupSessionByHandle(int64(jhandle)); sess != nil {
		sess.SetIdleStandby(jidle != 0)
	}
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeCloseControlStreams
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeCloseControlStreams(env *C.JNIEnv, cls C.jclass, jhandle C.jlong) {
	if sess := lookupSessionByHandle(int64(jhandle)); sess != nil {
		sess.CloseControlStreams()
	}
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeCloseStandbyTunnels
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeCloseStandbyTunnels(env *C.JNIEnv, cls C.jclass) {
	closeStandbySlots()
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeCloseSharedRoom
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeCloseSharedRoom(env *C.JNIEnv, cls C.jclass, jroom C.jstring) {
	closeSharedRoomIfStandby(fromJString(env, jroom))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeListReadySharedRoomsJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeListReadySharedRoomsJson(env *C.JNIEnv, cls C.jclass) C.jstring {
	return toJSONCString(env, listReadySharedRooms())
}

type jniDebugNetemResponse struct {
	Ok     bool   `json:"ok"`
	Preset string `json:"preset,omitempty"`
	Error  string `json:"error,omitempty"`
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetDebugNetemJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetDebugNetemJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jspec C.jstring) C.jstring {
	spec := fromJString(env, jspec)
	sess := lookupSessionByHandle(int64(jhandle))
	if sess == nil {
		return toJSONCString(env, jniDebugNetemResponse{Ok: false, Error: "tunnel stopped"})
	}
	prof, err := sess.SetDebugNetem(spec)
	if err != nil {
		return toJSONCString(env, jniDebugNetemResponse{Ok: false, Error: err.Error()})
	}
	preset := prof.Preset
	if !prof.IsEnabled() {
		preset = "off"
	}
	return toJSONCString(env, jniDebugNetemResponse{Ok: true, Preset: preset})
}

type jniPortForwardsResponse struct {
	Ok                 bool                           `json:"ok"`
	Statuses           []tunnel.PortForwardRuleStatus `json:"statuses,omitempty"`
	ReverseUnsupported bool                           `json:"reverseUnsupported,omitempty"`
	Error              string                         `json:"error,omitempty"`
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetPortForwardsJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetPortForwardsJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jrules C.jstring) C.jstring {
	rulesJSON := fromJString(env, jrules)
	sess := lookupSessionByHandle(int64(jhandle))
	if sess == nil {
		return toJSONCString(env, jniPortForwardsResponse{Ok: false, Error: "tunnel stopped"})
	}
	var rules []tunnel.PortForwardRule
	if strings.TrimSpace(rulesJSON) != "" {
		if err := json.Unmarshal([]byte(rulesJSON), &rules); err != nil {
			return toJSONCString(env, jniPortForwardsResponse{Ok: false, Error: "端口转发规则解析失败: " + err.Error()})
		}
	}
	statuses, err := sess.SetPortForwardRules(rules)
	if err != nil {
		return toJSONCString(env, jniPortForwardsResponse{Ok: false, Statuses: statuses, Error: err.Error()})
	}
	updateLeasePortForwardsFlag(int64(jhandle), len(rules) > 0)
	return toJSONCString(env, jniPortForwardsResponse{
		Ok:                 true,
		Statuses:           statuses,
		ReverseUnsupported: sess.Status().ReverseForwardUnsupported,
	})
}

type jniFileOpRequest struct {
	Op             string   `json:"op"`
	Path           string   `json:"path,omitempty"`
	ParentPath     string   `json:"parentPath,omitempty"`
	Name           string   `json:"name,omitempty"`
	NewName        string   `json:"newName,omitempty"`
	Paths          []string `json:"paths,omitempty"`
	DestDir        string   `json:"destDir,omitempty"`
	ShowHidden     bool     `json:"showHidden,omitempty"`
	ConflictPolicy string   `json:"conflictPolicy,omitempty"`
	TaskID         string   `json:"taskId,omitempty"`
	PeerID         string   `json:"peerId,omitempty"`
	PeerName       string   `json:"peerName,omitempty"`
}

type jniFileOpResponse struct {
	Ok               bool                      `json:"ok"`
	Unsupported      bool                      `json:"unsupported,omitempty"`
	PermissionDenied bool                      `json:"permissionDenied,omitempty"`
	PermissionHint   string                    `json:"permissionHint,omitempty"`
	Roots            *tunnel.FileRootsResponse `json:"roots,omitempty"`
	List             *tunnel.FileListResponse  `json:"list,omitempty"`
	Entry            *tunnel.FileEntry         `json:"entry,omitempty"`
	Deleted          int                       `json:"deleted,omitempty"`
	Task             *tunnel.FileTransferTask  `json:"task,omitempty"`
	Tasks            []tunnel.FileTransferTask `json:"tasks,omitempty"`
	Error            string                    `json:"error,omitempty"`
}

func makeJNIFileErrResp(err error) jniFileOpResponse {
	return jniFileOpResponse{
		Ok:               false,
		Unsupported:      tunnel.IsFileTransferUnsupported(err),
		PermissionDenied: tunnel.IsFilePermissionDenied(err),
		Error:            err.Error(),
	}
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeFileOpJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeFileOpJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jreq C.jstring) C.jstring {
	reqJSON := fromJString(env, jreq)
	sess := lookupSessionByHandle(int64(jhandle))
	if sess == nil {
		return toJSONCString(env, jniFileOpResponse{Ok: false, Error: "tunnel stopped"})
	}
	var req jniFileOpRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return toJSONCString(env, jniFileOpResponse{Ok: false, Error: "文件操作参数解析失败: " + err.Error()})
	}
	hub := sess.FileHub()
	if hub == nil {
		return toJSONCString(env, jniFileOpResponse{Ok: false, Error: "文件传输模块未初始化"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	switch strings.TrimSpace(req.Op) {
	case "roots":
		roots, err := hub.RemoteRoots(ctx)
		if err != nil {
			return toJSONCString(env, makeJNIFileErrResp(err))
		}
		return toJSONCString(env, jniFileOpResponse{
			Ok:               true,
			PermissionDenied: roots.PermissionDenied,
			PermissionHint:   roots.PermissionHint,
			Roots:            &roots,
		})
	case "list":
		lst, err := hub.RemoteListDir(ctx, req.Path, req.ShowHidden)
		if err != nil {
			return toJSONCString(env, makeJNIFileErrResp(err))
		}
		return toJSONCString(env, jniFileOpResponse{
			Ok:               true,
			PermissionDenied: lst.PermissionDenied,
			PermissionHint:   lst.PermissionHint,
			List:             &lst,
		})
	case "mkdir":
		base := req.ParentPath
		if base == "" {
			base = req.Path
		}
		ent, err := hub.RemoteMkdir(ctx, base, req.Name)
		if err != nil {
			return toJSONCString(env, makeJNIFileErrResp(err))
		}
		return toJSONCString(env, jniFileOpResponse{Ok: true, Entry: &ent})
	case "rename":
		ent, err := hub.RemoteRename(ctx, req.Path, req.NewName)
		if err != nil {
			return toJSONCString(env, makeJNIFileErrResp(err))
		}
		return toJSONCString(env, jniFileOpResponse{Ok: true, Entry: &ent})
	case "delete":
		cnt, err := hub.RemoteDelete(ctx, req.Paths)
		if err != nil {
			resp := makeJNIFileErrResp(err)
			resp.Deleted = cnt
			return toJSONCString(env, resp)
		}
		return toJSONCString(env, jniFileOpResponse{Ok: true, Deleted: cnt})
	case "start_upload":
		task, err := hub.StartUpload(req.PeerID, req.PeerName, req.Paths, req.DestDir, req.ConflictPolicy)
		if err != nil {
			return toJSONCString(env, makeJNIFileErrResp(err))
		}
		return toJSONCString(env, jniFileOpResponse{Ok: true, Task: &task})
	case "start_download":
		task, err := hub.StartDownload(req.PeerID, req.PeerName, req.Paths, req.DestDir, req.ConflictPolicy)
		if err != nil {
			return toJSONCString(env, makeJNIFileErrResp(err))
		}
		return toJSONCString(env, jniFileOpResponse{Ok: true, Task: &task})
	case "cancel_transfer":
		if !hub.CancelTransfer(req.TaskID) {
			return toJSONCString(env, jniFileOpResponse{Ok: false, Error: "未找到对应传输任务"})
		}
		return toJSONCString(env, jniFileOpResponse{Ok: true})
	case "retry_transfer":
		task, err := hub.RetryTransfer(req.TaskID, sess.QUICConn())
		if err != nil {
			return toJSONCString(env, makeJNIFileErrResp(err))
		}
		return toJSONCString(env, jniFileOpResponse{Ok: true, Task: &task})
	case "clear_transfers":
		hub.ClearFinishedTransfers()
		return toJSONCString(env, jniFileOpResponse{Ok: true, Tasks: hub.ListTransfers()})
	case "list_transfers":
		return toJSONCString(env, jniFileOpResponse{Ok: true, Tasks: hub.ListTransfers()})
	default:
		return toJSONCString(env, jniFileOpResponse{Ok: false, Error: "未知文件操作: " + req.Op})
	}
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStop
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStop(env *C.JNIEnv, cls C.jclass, jhandle C.jlong) {
	releaseHandleLease(int64(jhandle))
}

var standbySessions sync.Map

type jniExtendStandbyResponse struct {
	Ok     bool   `json:"ok"`
	Handle int64  `json:"handle,omitempty"`
	Error  string `json:"error,omitempty"`
}

type jniPollExtendInviteResponse struct {
	Ok        bool                      `json:"ok"`
	HasInvite bool                      `json:"hasInvite"`
	Invite    *tunnel.ExtendInviteEvent `json:"invite,omitempty"`
	Error     string                    `json:"error,omitempty"`
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStartExtendStandbyJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStartExtendStandbyJson(env *C.JNIEnv, cls C.jclass, jcfg C.jstring) C.jstring {
	cfgJSON := fromJString(env, jcfg)
	var cfg tunnel.ExtendStandbyConfig
	if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
		return toJSONCString(env, jniExtendStandbyResponse{Ok: false, Error: "待机参数解析失败: " + err.Error()})
	}
	client, err := tunnel.StartExtendStandby(context.Background(), cfg)
	if err != nil {
		return toJSONCString(env, jniExtendStandbyResponse{Ok: false, Error: err.Error()})
	}
	h := handleSeq.Add(1)
	standbySessions.Store(h, client)
	return toJSONCString(env, jniExtendStandbyResponse{Ok: true, Handle: h})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativePollExtendInviteJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativePollExtendInviteJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jtimeoutMs C.jint) C.jstring {
	v, ok := standbySessions.Load(int64(jhandle))
	if !ok {
		return toJSONCString(env, jniPollExtendInviteResponse{Ok: false, Error: "standby stopped"})
	}
	timeoutMs := int(jtimeoutMs)
	if timeoutMs < 50 {
		timeoutMs = 50
	} else if timeoutMs > 5000 {
		timeoutMs = 5000
	}
	ev, has, err := v.(*tunnel.ExtendStandbyClient).PollInvite(time.Duration(timeoutMs) * time.Millisecond)
	if err != nil {
		return toJSONCString(env, jniPollExtendInviteResponse{Ok: false, Error: err.Error()})
	}
	if !has {
		return toJSONCString(env, jniPollExtendInviteResponse{Ok: true, HasInvite: false})
	}
	return toJSONCString(env, jniPollExtendInviteResponse{Ok: true, HasInvite: true, Invite: &ev})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStopExtendStandby
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStopExtendStandby(env *C.JNIEnv, cls C.jclass, jhandle C.jlong) {
	if v, ok := standbySessions.LoadAndDelete(int64(jhandle)); ok {
		_ = v.(*tunnel.ExtendStandbyClient).Close()
	}
}

type jniKickRemoteSessionRequest struct {
	ServerHost       string                    `json:"serverHost,omitempty"`
	ServerPort       int                       `json:"serverPort,omitempty"`
	ServerAddr       string                    `json:"serverAddr,omitempty"`
	RelayServers     []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	Room             string                    `json:"room"`
	Token            string                    `json:"token"`
	ServerToken      string                    `json:"serverToken,omitempty"`
	PeerFingerprint  string                    `json:"peerFingerprint"`
	IdentityDir      string                    `json:"identityDir"`
	SessionID        string                    `json:"sessionId,omitempty"`
	DeviceName       string                    `json:"deviceName,omitempty"`
	TimeoutMs        int                       `json:"timeoutMs,omitempty"`
	LanDiscoveryPort int                       `json:"lanDiscoveryPort,omitempty"`
}

type jniKickRemoteSessionResponse struct {
	Ok          bool                          `json:"ok"`
	KickedCount int                           `json:"kickedCount"`
	Controllers []tunnel.RemoteControllerInfo `json:"controllers,omitempty"`
	Error       string                        `json:"error,omitempty"`
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeKickRemoteSessionJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeKickRemoteSessionJson(env *C.JNIEnv, cls C.jclass, jreq C.jstring) C.jstring {
	reqJSON := fromJString(env, jreq)
	var req jniKickRemoteSessionRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return toJSONCString(env, jniKickRemoteSessionResponse{Ok: false, Error: "断开请求参数解析失败: " + err.Error()})
	}
	srvAddr := strings.TrimSpace(req.ServerAddr)
	if srvAddr == "" && strings.TrimSpace(req.ServerHost) != "" {
		port := req.ServerPort
		if port <= 0 || port > 65535 {
			port = 34880
		}
		srvAddr = tunnel.MergeJNIServerAddr(req.ServerHost, port)
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 2600 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res, err := tunnel.KickRemoteSession(ctx, tunnel.KickRemoteSessionRequest{
		ServerAddr:       srvAddr,
		RelayServers:     req.RelayServers,
		Room:             req.Room,
		Token:            req.Token,
		ServerToken:      req.ServerToken,
		PeerFingerprint:  req.PeerFingerprint,
		IdentityDir:      req.IdentityDir,
		SessionID:        req.SessionID,
		DeviceName:       req.DeviceName,
		LanDiscoveryPort: req.LanDiscoveryPort,
	})
	if err != nil {
		return toJSONCString(env, jniKickRemoteSessionResponse{Ok: false, Error: err.Error()})
	}
	return toJSONCString(env, jniKickRemoteSessionResponse{
		Ok:          true,
		KickedCount: res.KickedCount,
		Controllers: res.Controllers,
	})
}

type jniSyncPunchStrengthRequest struct {
	ServerHost       string                    `json:"serverHost"`
	ServerPort       int                       `json:"serverPort"`
	ServerAddr       string                    `json:"serverAddr,omitempty"`
	RelayServers     []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	Room             string                    `json:"room"`
	Token            string                    `json:"token"`
	ServerToken      string                    `json:"serverToken,omitempty"`
	PeerFingerprint  string                    `json:"peerFingerprint"`
	IdentityDir      string                    `json:"identityDir"`
	PunchStrength    string                    `json:"punchStrength"`
	UpdatedAtMs      int64                     `json:"updatedAtMs"`
	TimeoutMs        int                       `json:"timeoutMs,omitempty"`
	LanDiscoveryPort int                       `json:"lanDiscoveryPort,omitempty"`
}

type jniSyncPunchStrengthResponse struct {
	Ok            bool   `json:"ok"`
	PunchStrength string `json:"punchStrength,omitempty"`
	UpdatedAtMs   int64  `json:"updatedAtMs,omitempty"`
	Error         string `json:"error,omitempty"`
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSyncPunchStrengthJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSyncPunchStrengthJson(env *C.JNIEnv, cls C.jclass, jreq C.jstring) C.jstring {
	reqJSON := fromJString(env, jreq)
	var req jniSyncPunchStrengthRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return toJSONCString(env, jniSyncPunchStrengthResponse{Ok: false, Error: "同步参数解析失败: " + err.Error()})
	}
	srvAddr := strings.TrimSpace(req.ServerAddr)
	if srvAddr == "" && strings.TrimSpace(req.ServerHost) != "" {
		port := req.ServerPort
		if port <= 0 || port > 65535 {
			port = 34880
		}
		srvAddr = tunnel.MergeJNIServerAddr(req.ServerHost, port)
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 2600 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res, err := tunnel.SyncPeerPunchStrengthViaSignaling(ctx, tunnel.SyncPunchStrengthRequest{
		ServerAddr:       srvAddr,
		RelayServers:     req.RelayServers,
		Room:             req.Room,
		Token:            req.Token,
		ServerToken:      req.ServerToken,
		PeerFingerprint:  req.PeerFingerprint,
		IdentityDir:      req.IdentityDir,
		PunchStrength:    req.PunchStrength,
		UpdatedAtMs:      req.UpdatedAtMs,
		LanDiscoveryPort: req.LanDiscoveryPort,
	})
	if err != nil {
		return toJSONCString(env, jniSyncPunchStrengthResponse{Ok: false, Error: err.Error()})
	}
	return toJSONCString(env, jniSyncPunchStrengthResponse{
		Ok:            true,
		PunchStrength: res.PunchStrength,
		UpdatedAtMs:   res.UpdatedAtMs,
	})
}

type jniUnpairRemotePeerRequest struct {
	ServerHost           string                    `json:"serverHost"`
	ServerPort           int                       `json:"serverPort"`
	ServerAddr           string                    `json:"serverAddr,omitempty"`
	RelayServers         []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	Room                 string                    `json:"room"`
	Token                string                    `json:"token"`
	ServerToken          string                    `json:"serverToken,omitempty"`
	PeerFingerprint      string                    `json:"peerFingerprint"`
	IdentityDir          string                    `json:"identityDir"`
	LocalHostFingerprint string                    `json:"localHostFingerprint,omitempty"`
	DeviceName           string                    `json:"deviceName,omitempty"`
	UnpairedAtMs         int64                     `json:"unpairedAtMs,omitempty"`
	TimeoutMs            int                       `json:"timeoutMs,omitempty"`
	LanDiscoveryPort     int                       `json:"lanDiscoveryPort,omitempty"`
}

type jniUnpairRemotePeerResponse struct {
	Ok    bool   `json:"ok"`
	Acked bool   `json:"acked"`
	Error string `json:"error,omitempty"`
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeUnpairRemotePeerJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeUnpairRemotePeerJson(env *C.JNIEnv, cls C.jclass, jreq C.jstring) C.jstring {
	reqJSON := fromJString(env, jreq)
	var req jniUnpairRemotePeerRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return toJSONCString(env, jniUnpairRemotePeerResponse{Ok: false, Error: "解绑请求参数解析失败: " + err.Error()})
	}
	srvAddr := strings.TrimSpace(req.ServerAddr)
	if srvAddr == "" && strings.TrimSpace(req.ServerHost) != "" {
		port := req.ServerPort
		if port <= 0 || port > 65535 {
			port = 34880
		}
		srvAddr = tunnel.MergeJNIServerAddr(req.ServerHost, port)
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 2200 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res, err := tunnel.UnpairRemotePeer(ctx, tunnel.UnpairRemotePeerRequest{
		ServerAddr:           srvAddr,
		RelayServers:         req.RelayServers,
		Room:                 req.Room,
		Token:                req.Token,
		ServerToken:          req.ServerToken,
		PeerFingerprint:      req.PeerFingerprint,
		IdentityDir:          req.IdentityDir,
		LocalHostFingerprint: req.LocalHostFingerprint,
		DeviceName:           req.DeviceName,
		UnpairedAtMs:         req.UnpairedAtMs,
		LanDiscoveryPort:     req.LanDiscoveryPort,
	})
	if err != nil {
		return toJSONCString(env, jniUnpairRemotePeerResponse{Ok: false, Error: err.Error()})
	}
	return toJSONCString(env, jniUnpairRemotePeerResponse{
		Ok:    true,
		Acked: res.Acked,
	})
}

type androidHostHandle struct {
	svc      *tunnel.HostService
	cancel   context.CancelFunc
	done     chan struct{}
	stateDir string
}

var hostSessions sync.Map // int64 -> *androidHostHandle

type jniStartHostRequest struct {
	StateDir                   string                    `json:"stateDir"`
	HostName                   string                    `json:"hostName,omitempty"`
	Room                       string                    `json:"room,omitempty"`
	Token                      string                    `json:"token,omitempty"`
	ServerHost                 string                    `json:"serverHost,omitempty"`
	ServerPort                 int                       `json:"serverPort,omitempty"`
	RelayServers               []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	ServerToken                string                    `json:"serverToken,omitempty"`
	StreamTargetAddr           string                    `json:"streamTargetAddr"`
	StreamAuthToken            string                    `json:"streamAuthToken,omitempty"`
	OnDemandStream             bool                      `json:"onDemandStream,omitempty"`
	RegisterIntervalSec        int                       `json:"registerIntervalSec,omitempty"`
	StandbyRegisterIntervalSec int                       `json:"standbyRegisterIntervalSec,omitempty"`
	LanPairPort                int                       `json:"lanPairPort,omitempty"`
	ScreenWidth                int                       `json:"screenWidth,omitempty"`
	ScreenHeight               int                       `json:"screenHeight,omitempty"`
	HostClientFingerprint      string                    `json:"hostClientFingerprint,omitempty"`
	ClientIdentityDir          string                    `json:"clientIdentityDir,omitempty"`
	DisableOverlayDiscovery    bool                      `json:"disableOverlayDiscovery,omitempty"`
}

type jniStartHostResponse struct {
	Ok          bool   `json:"ok"`
	Handle      int64  `json:"handle,omitempty"`
	Room        string `json:"room,omitempty"`
	HostName    string `json:"hostName,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	LocalPort   int    `json:"localPort,omitempty"`
	LocalPort6  int    `json:"localPort6,omitempty"`
	LanPairPort int    `json:"lanPairPort,omitempty"`
	Error       string `json:"error,omitempty"`
}

type jniHostStatusResponse struct {
	Ok             bool                          `json:"ok"`
	Running        bool                          `json:"running"`
	Room           string                        `json:"room,omitempty"`
	HostName       string                        `json:"hostName,omitempty"`
	Fingerprint    string                        `json:"fingerprint,omitempty"`
	LocalPort      int                           `json:"localPort,omitempty"`
	LocalPort6     int                           `json:"localPort6,omitempty"`
	LanPairPort    int                           `json:"lanPairPort,omitempty"`
	Controllers            []tunnel.RemoteControllerInfo `json:"controllers,omitempty"`
	ActiveServiceConnCount int                           `json:"activeServiceConnCount,omitempty"`
	Pairing                *tunnel.PairingStatusReply    `json:"pairing,omitempty"`
	TrustedClients []tunnel.AuthorizedClientInfo `json:"trustedClients,omitempty"`
	PendingUnpairs []tunnel.PendingUnpairRecord  `json:"pendingUnpairs,omitempty"`
	Error          string                        `json:"error,omitempty"`
}

type jniHostPairingResponse struct {
	Ok      bool                       `json:"ok"`
	Pairing *tunnel.PairingStatusReply `json:"pairing,omitempty"`
	Error   string                     `json:"error,omitempty"`
}

type jniHostClientActionResponse struct {
	Ok             bool                          `json:"ok"`
	Changed        bool                          `json:"changed"`
	TrustedClients []tunnel.AuthorizedClientInfo `json:"trustedClients,omitempty"`
	PendingUnpairs []tunnel.PendingUnpairRecord  `json:"pendingUnpairs,omitempty"`
	Error          string                        `json:"error,omitempty"`
}

type jniHostKickControllerResponse struct {
	Ok          bool                          `json:"ok"`
	KickedCount int                           `json:"kickedCount"`
	Controllers []tunnel.RemoteControllerInfo `json:"controllers,omitempty"`
	Error       string                        `json:"error,omitempty"`
}

type jniPollHostStreamConsentResponse struct {
	Ok         bool                       `json:"ok"`
	HasEvent   bool                       `json:"hasEvent"`
	Event      *tunnel.StreamConsentEvent `json:"event,omitempty"`
	Error      string                     `json:"error,omitempty"`
}

type jniHostRespondStreamConsentResponse struct {
	Ok       bool   `json:"ok"`
	Resolved bool   `json:"resolved"`
	Error    string `json:"error,omitempty"`
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStartHostJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStartHostJson(env *C.JNIEnv, cls C.jclass, jcfg C.jstring) C.jstring {
	cfgJSON := fromJString(env, jcfg)
	var req jniStartHostRequest
	if err := json.Unmarshal([]byte(cfgJSON), &req); err != nil {
		return toJSONCString(env, jniStartHostResponse{Ok: false, Error: "被控端参数解析失败: " + err.Error()})
	}
	streamTarget := strings.TrimSpace(req.StreamTargetAddr)
	if streamTarget == "" && req.OnDemandStream {
		streamTarget = "pending"
	}
	if streamTarget == "" {
		return toJSONCString(env, jniStartHostResponse{Ok: false, Error: "缺少本地串流服务地址"})
	}
	port := req.ServerPort
	if port <= 0 || port > 65535 {
		port = 34880
	}
	srvAddr := ""
	if strings.TrimSpace(req.ServerHost) != "" {
		srvAddr = tunnel.MergeJNIServerAddr(req.ServerHost, port)
	}
	normRelays := tunnel.NormalizeRelayServerEntries(req.RelayServers, port)
	stateDir := strings.TrimSpace(req.StateDir)
	if stateDir == "" {
		stateDir = filepath.Join(tunnel.DefaultStateDir(), "host")
	}
	hostToken := strings.TrimSpace(req.Token)
	if hostToken == "" {
		loadedTok, tokErr := tunnel.LoadOrCreateHostToken(tunnel.HostTokenFilePath(stateDir))
		if tokErr != nil {
			return toJSONCString(env, jniStartHostResponse{Ok: false, Error: "加载/生成主机密钥失败: " + tokErr.Error()})
		}
		hostToken = loadedTok
	}
	hostClientFP := strings.TrimSpace(req.HostClientFingerprint)
	if hostClientFP == "" {
		cliDir := strings.TrimSpace(req.ClientIdentityDir)
		if cliDir == "" {
			cliDir = filepath.Dir(stateDir)
		}
		if cliDir != "" {
			if cliID, cErr := tunnel.LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "ldq-rdp-client"); cErr == nil && cliID != nil {
				hostClientFP = cliID.Fingerprint
			}
		}
	}

	svc, err := tunnel.StartHost(tunnel.HostConfig{
		ServerAddr:                 srvAddr,
		RelayServers:               normRelays,
		Room:                       req.Room,
		HostName:                   req.HostName,
		Token:                      hostToken,
		ServerToken:                req.ServerToken,
		TargetAddr:                 "off",
		StreamTargetAddr:           streamTarget,
		StreamAuthToken:            req.StreamAuthToken,
		DisableAutoStreamer:        true,
		OnDemandStream:             req.OnDemandStream,
		RegisterIntervalSec:        req.RegisterIntervalSec,
		StandbyRegisterIntervalSec: req.StandbyRegisterIntervalSec,
		StateDir:                   stateDir,
		HostClientFingerprint:      hostClientFP,
		LanPairPort:                req.LanPairPort,
		DisableOverlayDiscovery:    req.DisableOverlayDiscovery,
		EnableHostPipe:             false,
		ScreenWidth:                req.ScreenWidth,
		ScreenHeight:               req.ScreenHeight,
		WallpaperProvider:          tunnel.NewFileWallpaperProvider(filepath.Join(stateDir, tunnel.HostWallpaperFileName)),
		STUNProbeAddrs:             nil,
	})
	if err != nil {
		return toJSONCString(env, jniStartHostResponse{Ok: false, Error: err.Error()})
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = svc.Run(ctx)
	}()

	h := handleSeq.Add(1)
	hostSessions.Store(h, &androidHostHandle{
		svc:      svc,
		cancel:   cancel,
		done:     done,
		stateDir: stateDir,
	})
	return toJSONCString(env, jniStartHostResponse{
		Ok:          true,
		Handle:      h,
		Room:        svc.EffectiveRoom(),
		HostName:    svc.HostName(),
		Fingerprint: svc.Fingerprint(),
		LocalPort:   svc.LocalPort(),
		LocalPort6:  svc.LocalPort6(),
		LanPairPort: svc.BoundLanPairPort(),
	})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStopHost
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeStopHost(env *C.JNIEnv, cls C.jclass, jhandle C.jlong) {
	if v, ok := hostSessions.LoadAndDelete(int64(jhandle)); ok {
		entry := v.(*androidHostHandle)
		if entry != nil {
			if entry.cancel != nil {
				entry.cancel()
			}
			if entry.svc != nil {
				_ = entry.svc.Close()
			}
			if entry.done != nil {
				select {
				case <-entry.done:
				case <-time.After(1500 * time.Millisecond):
				}
			}
		}
	}
}

func loadHostHandle(jhandle C.jlong) (*androidHostHandle, bool) {
	v, ok := hostSessions.Load(int64(jhandle))
	if !ok || v == nil {
		return nil, false
	}
	entry, ok2 := v.(*androidHostHandle)
	if !ok2 || entry == nil || entry.svc == nil {
		return nil, false
	}
	return entry, true
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeGetHostStatusJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeGetHostStatusJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong) C.jstring {
	entry, ok := loadHostHandle(jhandle)
	if !ok {
		return toJSONCString(env, jniHostStatusResponse{Ok: false, Running: false, Error: "host stopped"})
	}
	running := true
	select {
	case <-entry.done:
		running = false
	default:
	}
	pair := entry.svc.PairingStatus()
	return toJSONCString(env, jniHostStatusResponse{
		Ok:                     true,
		Running:                running,
		Room:                   entry.svc.EffectiveRoom(),
		HostName:               entry.svc.HostName(),
		Fingerprint:            entry.svc.Fingerprint(),
		LocalPort:              entry.svc.LocalPort(),
		LocalPort6:             entry.svc.LocalPort6(),
		LanPairPort:            entry.svc.BoundLanPairPort(),
		Controllers:            entry.svc.SnapshotControlStatus(),
		ActiveServiceConnCount: entry.svc.ActiveServiceConnCount(),
		Pairing:                &pair,
		TrustedClients:         entry.svc.TrustedClients(),
		PendingUnpairs:         entry.svc.PendingUnpairs(),
	})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostStartPairingJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostStartPairingJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong) C.jstring {
	entry, ok := loadHostHandle(jhandle)
	if !ok {
		return toJSONCString(env, jniHostPairingResponse{Ok: false, Error: "host stopped"})
	}
	pair, err := entry.svc.StartPairing()
	if err != nil {
		return toJSONCString(env, jniHostPairingResponse{Ok: false, Error: err.Error()})
	}
	return toJSONCString(env, jniHostPairingResponse{Ok: true, Pairing: &pair})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostCancelPairingJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostCancelPairingJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong) C.jstring {
	entry, ok := loadHostHandle(jhandle)
	if !ok {
		return toJSONCString(env, jniHostPairingResponse{Ok: false, Error: "host stopped"})
	}
	pair := entry.svc.CancelPairing()
	return toJSONCString(env, jniHostPairingResponse{Ok: true, Pairing: &pair})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUnpinClientJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUnpinClientJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jfp C.jstring) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(int64(jhandle), "", "unpin", fromJString(env, jfp), "", false))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUnpinClientPassiveJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUnpinClientPassiveJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jfp C.jstring) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(int64(jhandle), "", "unpin_passive", fromJString(env, jfp), "", false))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostRenameClientJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostRenameClientJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jfp C.jstring, jname C.jstring) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(int64(jhandle), "", "rename", fromJString(env, jfp), fromJString(env, jname), false))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientControlJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientControlJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jfp C.jstring, jallowed C.jboolean) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(int64(jhandle), "", "set_control", fromJString(env, jfp), "", jallowed != 0))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientControlOfflineJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientControlOfflineJson(env *C.JNIEnv, cls C.jclass, jstateDir C.jstring, jfp C.jstring, jallowed C.jboolean) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(0, fromJString(env, jstateDir), "set_control", fromJString(env, jfp), "", jallowed != 0))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientIdleAccessJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientIdleAccessJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jfp C.jstring, jallowed C.jboolean) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(int64(jhandle), "", "set_idle_access", fromJString(env, jfp), "", jallowed != 0))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientIdleAccessOfflineJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientIdleAccessOfflineJson(env *C.JNIEnv, cls C.jclass, jstateDir C.jstring, jfp C.jstring, jallowed C.jboolean) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(0, fromJString(env, jstateDir), "set_idle_access", fromJString(env, jfp), "", jallowed != 0))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientIdleTerminalJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientIdleTerminalJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jfp C.jstring, jallowed C.jboolean) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(int64(jhandle), "", "set_idle_terminal", fromJString(env, jfp), "", jallowed != 0))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientIdleTerminalOfflineJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetClientIdleTerminalOfflineJson(env *C.JNIEnv, cls C.jclass, jstateDir C.jstring, jfp C.jstring, jallowed C.jboolean) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(0, fromJString(env, jstateDir), "set_idle_terminal", fromJString(env, jfp), "", jallowed != 0))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalListJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalListJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong) C.jstring {
	return toJSONCString(env, jniTerminalList(int64(jhandle)))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalKillJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalKillJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jsessionId C.jstring) C.jstring {
	return toJSONCString(env, jniTerminalKill(int64(jhandle), fromJString(env, jsessionId)))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalRenameJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalRenameJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jsessionId C.jstring, jtitle C.jstring) C.jstring {
	return toJSONCString(env, jniTerminalRename(int64(jhandle), fromJString(env, jsessionId), fromJString(env, jtitle)))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalReorderJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalReorderJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jsessionIdsJson C.jstring) C.jstring {
	return toJSONCString(env, jniTerminalReorder(int64(jhandle), fromJString(env, jsessionIdsJson)))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalOpenJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalOpenJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jreq C.jstring) C.jstring {
	return toJSONCString(env, jniTerminalOpen(int64(jhandle), fromJString(env, jreq)))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalWriteBase64
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalWriteBase64(env *C.JNIEnv, cls C.jclass, jtermHandle C.jlong, jdataB64 C.jstring) C.jboolean {
	if jniTerminalWriteBase64(int64(jtermHandle), fromJString(env, jdataB64)) {
		return 1
	}
	return 0
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalResize
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalResize(env *C.JNIEnv, cls C.jclass, jtermHandle C.jlong, jcols C.jint, jrows C.jint) C.jboolean {
	if jniTerminalResize(int64(jtermHandle), int(jcols), int(jrows)) {
		return 1
	}
	return 0
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalPollEventJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalPollEventJson(env *C.JNIEnv, cls C.jclass, jtermHandle C.jlong, jtimeoutMs C.jint) C.jstring {
	return toJSONCString(env, jniTerminalPollEvent(int64(jtermHandle), int(jtimeoutMs)))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalClose
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalClose(env *C.JNIEnv, cls C.jclass, jtermHandle C.jlong, jkill C.jboolean) {
	jniTerminalClose(int64(jtermHandle), jkill != 0)
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalStagePasteJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeTerminalStagePasteJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jsessionId C.jstring, jlocalPath C.jstring, jkind C.jstring) C.jstring {
	return toJSONCString(env, jniTerminalStagePaste(int64(jhandle), fromJString(env, jsessionId), fromJString(env, jlocalPath), fromJString(env, jkind)))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUnpinClientOfflineJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUnpinClientOfflineJson(env *C.JNIEnv, cls C.jclass, jstateDir C.jstring, jfp C.jstring) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(0, fromJString(env, jstateDir), "unpin", fromJString(env, jfp), "", false))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUnpinClientPassiveOfflineJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUnpinClientPassiveOfflineJson(env *C.JNIEnv, cls C.jclass, jstateDir C.jstring, jfp C.jstring) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(0, fromJString(env, jstateDir), "unpin_passive", fromJString(env, jfp), "", false))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostAckPendingUnpairsJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostAckPendingUnpairsJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jstateDir C.jstring, jfpsJson C.jstring, jmaxMs C.jlong) C.jstring {
	rawFPs := fromJString(env, jfpsJson)
	var fps []string
	if strings.TrimSpace(rawFPs) != "" {
		if err := json.Unmarshal([]byte(rawFPs), &fps); err != nil {
			return toJSONCString(env, jniHostClientActionResponse{Ok: false, Error: "解绑确认列表解析失败: " + err.Error()})
		}
	}
	handle := int64(jhandle)
	maxMs := int64(jmaxMs)
	if handle > 0 {
		if entry, ok := loadHostHandle(jhandle); ok {
			changed := entry.svc.AckPendingUnpairs(fps, maxMs)
			return toJSONCString(env, jniHostClientActionResponse{
				Ok:             true,
				Changed:        changed,
				TrustedClients: entry.svc.TrustedClients(),
				PendingUnpairs: entry.svc.PendingUnpairs(),
			})
		}
	}
	dir := resolveAndroidHostStateDir(fromJString(env, jstateDir), "")
	if dir == "" {
		return toJSONCString(env, jniHostClientActionResponse{Ok: false, Error: "host state directory required"})
	}
	store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(dir), nil)
	changed := store.AckPendingUnpairs(fps, maxMs)
	return toJSONCString(env, jniHostClientActionResponse{
		Ok:             true,
		Changed:        changed,
		TrustedClients: tunnel.BuildAuthorizedClientList(tunnel.ServiceConfig{StateDir: dir}),
		PendingUnpairs: store.PendingUnpairs(),
	})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostRenameClientOfflineJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostRenameClientOfflineJson(env *C.JNIEnv, cls C.jclass, jstateDir C.jstring, jfp C.jstring, jname C.jstring) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(0, fromJString(env, jstateDir), "rename", fromJString(env, jfp), fromJString(env, jname), false))
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostListTrustedClientsJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostListTrustedClientsJson(env *C.JNIEnv, cls C.jclass, jstateDir C.jstring) C.jstring {
	return toJSONCString(env, executeAndroidTrustedClientAction(0, fromJString(env, jstateDir), "list", "", "", false))
}

func executeAndroidTrustedClientAction(handle int64, stateDir, action, fp, name string, allowed bool) jniHostClientActionResponse {
	if handle > 0 {
		if entry, ok := loadHostHandle(C.jlong(handle)); ok {
			var changed bool
			switch action {
			case "unpin":
				changed = entry.svc.UnpinClient(fp)
			case "unpin_passive":
				changed = entry.svc.UnpinClientPassive(fp)
			case "rename":
				changed = entry.svc.RenameClient(fp, name)
			case "set_control":
				changed = entry.svc.SetClientControlAllowed(fp, allowed)
			case "set_idle_access":
				if allowed && !entry.svc.TrustedClientsHasControl(fp) {
					return jniHostClientActionResponse{Ok: false, Error: "请先开启“允许该设备控制本机”"}
				}
				changed = entry.svc.SetClientIdleAccessAllowed(fp, allowed)
			case "set_idle_terminal":
				if allowed && !entry.svc.TrustedClientsHasControl(fp) {
					return jniHostClientActionResponse{Ok: false, Error: "请先开启“允许该设备控制本机”"}
				}
				changed = entry.svc.SetClientIdleTerminalAllowed(fp, allowed)
			case "list":
				changed = false
			}
			return jniHostClientActionResponse{
				Ok:             true,
				Changed:        changed,
				TrustedClients: entry.svc.TrustedClients(),
				PendingUnpairs: entry.svc.PendingUnpairs(),
			}
		}
		if strings.TrimSpace(stateDir) == "" {
			return jniHostClientActionResponse{Ok: false, Error: "host stopped"}
		}
	}

	dir := resolveAndroidHostStateDir(stateDir, "")
	if dir == "" {
		return jniHostClientActionResponse{Ok: false, Error: "host state directory required"}
	}
	store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(dir), nil)
	var changed bool
	switch action {
	case "unpin":
		changed = store.Unpin(fp)
	case "unpin_passive":
		changed = store.UnpinPassive(fp)
	case "rename":
		changed = store.Rename(fp, name)
	case "set_control":
		changed = store.SetControlAllowed(fp, allowed)
	case "set_idle_access":
		if allowed && !store.IsControlAllowed(fp) {
			return jniHostClientActionResponse{Ok: false, Error: "请先开启“允许该设备控制本机”"}
		}
		changed = store.SetIdleAccessAllowed(fp, allowed)
	case "set_idle_terminal":
		if allowed && !store.IsControlAllowed(fp) {
			return jniHostClientActionResponse{Ok: false, Error: "请先开启“允许该设备控制本机”"}
		}
		changed = store.SetIdleTerminalAllowed(fp, allowed)
	case "list":
		changed = false
	default:
		return jniHostClientActionResponse{Ok: false, Error: "unsupported action"}
	}
	if changed {
		syncAndroidHostsByStateDir(dir)
	}
	clients := tunnel.BuildAuthorizedClientList(tunnel.ServiceConfig{StateDir: dir})
	return jniHostClientActionResponse{
		Ok:             true,
		Changed:        changed,
		TrustedClients: clients,
		PendingUnpairs: store.PendingUnpairs(),
	}
}

func resolveAndroidHostStateDir(explicitHostDir, fallbackCliDir string) string {
	dir := strings.TrimSpace(explicitHostDir)
	if dir != "" {
		return filepath.Clean(dir)
	}
	cliDir := strings.TrimSpace(fallbackCliDir)
	if cliDir != "" {
		parent := filepath.Dir(filepath.Clean(cliDir))
		if parent != "" && parent != "." && parent != string(filepath.Separator) {
			return filepath.Join(parent, "host")
		}
	}
	if def := strings.TrimSpace(tunnel.DefaultStateDir()); def != "" {
		return filepath.Join(def, "host")
	}
	return ""
}

func syncAndroidHostsByStateDir(hostStateDir string) {
	normDir := filepath.Clean(strings.TrimSpace(hostStateDir))
	hostSessions.Range(func(_, v any) bool {
		entry, _ := v.(*androidHostHandle)
		if entry == nil || entry.svc == nil {
			return true
		}
		if normDir == "" || filepath.Clean(entry.stateDir) == normDir {
			entry.svc.SyncTrustedClients()
		}
		return true
	})
}

func inferAndroidPeerDeviceType(hostOS, hostName string) string {
	switch tunnel.NormalizeHostOS(hostOS) {
	case "windows", "darwin", "linux":
		return "pc"
	default:
		return tunnel.NormalizeDeviceType(tunnel.ResolveClientDeviceType(hostName, ""))
	}
}

func buildAndroidInitiatorHostDescriptor(req jniPairRequest) (string, *tunnel.PeerHostDescriptor) {
	dir := resolveAndroidHostStateDir(req.HostStateDir, req.IdentityDir)
	if cliDir := strings.TrimSpace(req.IdentityDir); cliDir != "" {
		if cliID, cErr := tunnel.LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "ldq-rdp-client"); cErr == nil && cliID != nil {
			hostSessions.Range(func(_, v any) bool {
				entry, _ := v.(*androidHostHandle)
				if entry != nil && entry.svc != nil && (dir == "" || filepath.Clean(entry.stateDir) == dir) {
					entry.svc.SetHostClientFingerprint(cliID.Fingerprint)
				}
				return true
			})
		}
	}

	var activeDesc *tunnel.PeerHostDescriptor
	hostSessions.Range(func(_, v any) bool {
		entry, _ := v.(*androidHostHandle)
		if entry != nil && entry.svc != nil && (dir == "" || filepath.Clean(entry.stateDir) == dir) {
			if d := entry.svc.BuildLocalPeerHostDescriptor(); d != nil {
				activeDesc = d
				return false
			}
		}
		return true
	})
	if activeDesc != nil {
		if req.HostScreenWidth > 0 && req.HostScreenHeight > 0 && activeDesc.ScreenWidth <= 0 {
			activeDesc.ScreenWidth = req.HostScreenWidth
			activeDesc.ScreenHeight = req.HostScreenHeight
		}
		return dir, activeDesc
	}
	if dir == "" {
		return "", nil
	}
	hostName := tunnel.SanitizeDeviceName(req.HostName)
	if hostName == "" {
		hostName = tunnel.DefaultHostDisplayName()
	}
	room := strings.TrimSpace(req.HostRoom)
	var id *tunnel.DeviceIdentity
	var err error
	if room == "" {
		room, id, err = tunnel.LoadOrCreateHostRoom(dir, hostName)
	}
	if id == nil {
		id, err = tunnel.LoadOrCreateIdentity(tunnel.HostIdentityFilePath(dir), "ldq-rdp-host-"+room)
	}
	if err != nil || id == nil {
		return dir, nil
	}
	if room == "" {
		room = tunnel.FormatDefaultRoom(hostName, id.Fingerprint)
	}
	tok := strings.TrimSpace(req.HostToken)
	if tok == "" {
		if loadedTok, tErr := tunnel.LoadOrCreateHostToken(tunnel.HostTokenFilePath(dir)); tErr == nil {
			tok = loadedTok
		}
	}
	if tok == "" {
		return dir, nil
	}
	port := req.HostServerPort
	if port <= 0 || port > 65535 {
		port = 34880
	}
	srvAddr := ""
	if strings.TrimSpace(req.HostServerHost) != "" {
		srvAddr = tunnel.MergeJNIServerAddr(req.HostServerHost, port)
	}
	normRelays := tunnel.NormalizeRelayServerEntries(req.HostRelayServers, port)
	var wpB64, wpHash string
	if wpBytes, h, wErr := tunnel.NewFileWallpaperProvider(filepath.Join(dir, tunnel.HostWallpaperFileName))(); wErr == nil && len(wpBytes) > 0 {
		if b64 := base64.StdEncoding.EncodeToString(wpBytes); len(b64) <= 180*1024 {
			wpB64 = b64
			wpHash = h
		}
	}
	store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(dir), nil)
	desc := tunnel.NormalizePeerHostDescriptor(&tunnel.PeerHostDescriptor{
		HostName:        hostName,
		HostFingerprint: id.Fingerprint,
		HostOS:          tunnel.CurrentHostOS(),
		ServerAddr:      srvAddr,
		RelayServers:    normRelays,
		Room:            room,
		Token:           tok,
		ServerToken:     req.HostServerToken,
		StreamPort:      34890,
		WallpaperBase64: wpB64,
		WallpaperHash:   wpHash,
		ScreenWidth:     req.HostScreenWidth,
		ScreenHeight:    req.HostScreenHeight,
		PairedAtMs:      store.NextMonotonicTimestampMs(),
	})
	return dir, desc
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostKickControllerJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostKickControllerJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jsessionId C.jstring) C.jstring {
	entry, ok := loadHostHandle(jhandle)
	if !ok {
		return toJSONCString(env, jniHostKickControllerResponse{Ok: false, Error: "host stopped"})
	}
	sid := fromJString(env, jsessionId)
	kicked := entry.svc.KickControlSession(sid, "")
	return toJSONCString(env, jniHostKickControllerResponse{
		Ok:          true,
		KickedCount: kicked,
		Controllers: entry.svc.SnapshotControlStatus(),
	})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostInvalidateWallpaper
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostInvalidateWallpaper(env *C.JNIEnv, cls C.jclass, jhandle C.jlong) {
	if entry, ok := loadHostHandle(jhandle); ok {
		entry.svc.InvalidateWallpaperCache()
	}
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUpdateScreenSize
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUpdateScreenSize(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jw C.jint, jh C.jint) {
	if entry, ok := loadHostHandle(jhandle); ok {
		entry.svc.UpdateScreenSize(int(jw), int(jh))
	}
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUpdateRelayServersJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostUpdateRelayServersJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jrelaysJson C.jstring) C.jstring {
	entry, ok := loadHostHandle(jhandle)
	if !ok {
		return toJSONCString(env, map[string]any{"ok": false, "error": "host stopped"})
	}
	raw := strings.TrimSpace(fromJString(env, jrelaysJson))
	var relays []tunnel.RelayServerEntry
	if err := json.Unmarshal([]byte(raw), &relays); err != nil {
		return toJSONCString(env, map[string]any{"ok": false, "error": "invalid relayServers json: " + err.Error()})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	changed, err := entry.svc.UpdateRelayServers(ctx, relays)
	if err != nil {
		return toJSONCString(env, map[string]any{"ok": false, "error": err.Error()})
	}
	return toJSONCString(env, map[string]any{"ok": true, "changed": changed})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativePollHostStreamRequestJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativePollHostStreamRequestJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jtimeoutMs C.jint) C.jstring {
	entry, ok := loadHostHandle(jhandle)
	if !ok {
		return toJSONCString(env, jniPollHostStreamConsentResponse{Ok: false, Error: "host stopped"})
	}
	timeoutMs := int(jtimeoutMs)
	if timeoutMs <= 0 {
		timeoutMs = 1500
	} else if timeoutMs > 10000 {
		timeoutMs = 10000
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	ev, err := entry.svc.PollStreamConsent(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return toJSONCString(env, jniPollHostStreamConsentResponse{Ok: true, HasEvent: false})
		}
		return toJSONCString(env, jniPollHostStreamConsentResponse{Ok: false, Error: err.Error()})
	}
	return toJSONCString(env, jniPollHostStreamConsentResponse{Ok: true, HasEvent: true, Event: &ev})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostRespondStreamRequestJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostRespondStreamRequestJson(
	env *C.JNIEnv,
	cls C.jclass,
	jhandle C.jlong,
	jreqId C.jlong,
	jaccept C.jboolean,
	jreason C.jstring,
	jtargetAddr C.jstring,
	jauthToken C.jstring,
) C.jstring {
	entry, ok := loadHostHandle(jhandle)
	if !ok {
		return toJSONCString(env, jniHostRespondStreamConsentResponse{Ok: false, Error: "host stopped"})
	}
	resolved := entry.svc.RespondStreamConsent(
		uint64(jreqId),
		jaccept != 0,
		fromJString(env, jreason),
		fromJString(env, jtargetAddr),
		fromJString(env, jauthToken),
	)
	return toJSONCString(env, jniHostRespondStreamConsentResponse{Ok: true, Resolved: resolved})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetStreamTarget
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSetStreamTarget(
	env *C.JNIEnv,
	cls C.jclass,
	jhandle C.jlong,
	jtargetAddr C.jstring,
	jauthToken C.jstring,
) {
	if entry, ok := loadHostHandle(jhandle); ok {
		entry.svc.SetStreamTarget(fromJString(env, jtargetAddr), fromJString(env, jauthToken))
	}
}

type jniHostConfigRequest struct {
	StateDir string `json:"stateDir"`
	HostName string `json:"hostName"`
	Room     string `json:"room"`
	Token    string `json:"token"`
}

type jniHostConfigResponse struct {
	Ok          bool   `json:"ok"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Room        string `json:"room,omitempty"`
	Token       string `json:"token,omitempty"`
	Error       string `json:"error,omitempty"`
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostGetConfigJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostGetConfigJson(
	env *C.JNIEnv,
	cls C.jclass,
	jstateDir C.jstring,
	jhostName C.jstring,
) C.jstring {
	dir := resolveAndroidHostStateDir(fromJString(env, jstateDir), "")
	if dir == "" {
		return toJSONCString(env, jniHostConfigResponse{Ok: false, Error: "host state directory required"})
	}
	room, tok, fp, err := tunnel.LoadOrCreateHostConfig(dir, fromJString(env, jhostName))
	if err != nil {
		return toJSONCString(env, jniHostConfigResponse{Ok: false, Error: err.Error()})
	}
	return toJSONCString(env, jniHostConfigResponse{
		Ok:          true,
		Fingerprint: fp,
		Room:        room,
		Token:       tok,
	})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSaveConfigJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeHostSaveConfigJson(
	env *C.JNIEnv,
	cls C.jclass,
	jreq C.jstring,
) C.jstring {
	var req jniHostConfigRequest
	if err := json.Unmarshal([]byte(fromJString(env, jreq)), &req); err != nil {
		return toJSONCString(env, jniHostConfigResponse{Ok: false, Error: "被控配置解析失败: " + err.Error()})
	}
	dir := resolveAndroidHostStateDir(req.StateDir, "")
	if dir == "" {
		return toJSONCString(env, jniHostConfigResponse{Ok: false, Error: "host state directory required"})
	}
	room, tok, fp, err := tunnel.SaveHostConfig(dir, req.HostName, req.Room, req.Token)
	if err != nil {
		return toJSONCString(env, jniHostConfigResponse{Ok: false, Error: err.Error()})
	}
	return toJSONCString(env, jniHostConfigResponse{
		Ok:          true,
		Fingerprint: fp,
		Room:        room,
		Token:       tok,
	})
}
