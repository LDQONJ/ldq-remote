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
	PunchTimeoutMs        int    `json:"punchTimeoutMs"`
	DialTimeoutMs         int    `json:"dialTimeoutMs,omitempty"`
	MaxTotalTimeoutMs     int    `json:"maxTotalTimeoutMs,omitempty"`
	SkipUnreachableRelays bool                     `json:"skipUnreachableRelays,omitempty"`
	IdentityDir           string                   `json:"identityDir"`
	PeerFingerprint       string                   `json:"peerFingerprint"`
	DeviceName            string                   `json:"deviceName,omitempty"`
	DeviceType            string                   `json:"deviceType,omitempty"`
	PortForwards          []tunnel.PortForwardRule `json:"portForwards,omitempty"`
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
	ServerAddrs      []string                  `json:"serverAddrs,omitempty"`
	RelayServers     []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	RelayDisabled    bool                      `json:"relayDisabled,omitempty"`
	Error            string                    `json:"error,omitempty"`
}

type jniFingerprintResponse struct {
	Ok          bool   `json:"ok"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Error       string `json:"error,omitempty"`
}

type jniPairRequest struct {
	IdentityDir  string                    `json:"identityDir"`
	DeviceName   string                    `json:"deviceName"`
	DeviceType   string                    `json:"deviceType,omitempty"`
	QRURI        string                    `json:"qrUri,omitempty"`
	PinCode      string                    `json:"pinCode,omitempty"`
	ServerHost   string                    `json:"serverHost,omitempty"`
	ServerPort   int                       `json:"serverPort,omitempty"`
	RelayServers []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	ServerToken  string                    `json:"serverToken,omitempty"`
	TimeoutMs    int                       `json:"timeoutMs,omitempty"`
}

type jniPairResponse struct {
	Ok              bool     `json:"ok"`
	HostName        string   `json:"hostName,omitempty"`
	HostFingerprint string   `json:"hostFingerprint,omitempty"`
	LocalFP         string   `json:"localFingerprint,omitempty"`
	ServerHost      string                    `json:"serverHost,omitempty"`
	ServerPort      int                       `json:"serverPort,omitempty"`
	ServerAddrs     []string                  `json:"serverAddrs,omitempty"`
	RelayServers    []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	Room            string                    `json:"room,omitempty"`
	Token           string   `json:"token,omitempty"`
	ServerToken     string   `json:"serverToken,omitempty"`
	TargetPort      int      `json:"targetPort,omitempty"`
	StreamPort      int      `json:"streamPort,omitempty"`
	WallpaperBase64 string   `json:"wallpaperBase64,omitempty"`
	WallpaperHash   string   `json:"wallpaperHash,omitempty"`
	HostOS          string   `json:"hostOs,omitempty"`
	Error           string   `json:"error,omitempty"`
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
	handleSeq    atomic.Int64
	sessions     sync.Map // int64 -> *tunnel.ClientSession
	roomDialMu   sync.Mutex
	roomDialCoord = tunnel.NewRoomDialCoordinator()
	sessionRooms = make(map[int64]string)
)

func findActiveSessionForRoom(room string) *tunnel.ClientSession {
	roomKey := strings.TrimSpace(room)
	if roomKey == "" {
		return nil
	}
	roomDialMu.Lock()
	var handles []int64
	for h, r := range sessionRooms {
		if r == roomKey {
			handles = append(handles, h)
		}
	}
	roomDialMu.Unlock()
	for _, h := range handles {
		if v, ok := sessions.Load(h); ok {
			if sess, ok2 := v.(*tunnel.ClientSession); ok2 && sess != nil && sess.Status().Connected {
				return sess
			}
		}
	}
	return nil
}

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

	res, err := tunnel.PairHost(context.Background(), tunnel.PairHostRequest{
		IdentityDir:  req.IdentityDir,
		DeviceName:   req.DeviceName,
		DeviceType:   req.DeviceType,
		QRURI:        req.QRURI,
		PinCode:      req.PinCode,
		ServerAddr:   srvAddr,
		RelayServers: normRelays,
		ServerToken:  req.ServerToken,
		Timeout:      timeout,
	})
	if err != nil {
		return toJSONCString(env, jniPairResponse{Ok: false, Error: err.Error()})
	}
	return toJSONCString(env, jniPairResponse{
		Ok:              true,
		HostName:        res.HostName,
		HostFingerprint: res.HostFingerprint,
		LocalFP:         res.LocalFP,
		ServerHost:      res.ServerHost,
		ServerPort:      res.ServerPort,
		ServerAddrs:     res.ServerAddrs,
		RelayServers:    res.RelayServers,
		Room:            res.Room,
		Token:           res.Token,
		ServerToken:     res.ServerToken,
		TargetPort:      res.TargetPort,
		StreamPort:      res.StreamPort,
		WallpaperBase64: res.WallpaperBase64,
		WallpaperHash:   res.WallpaperHash,
		HostOS:          res.HostOS,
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
	v, ok := sessions.Load(int64(jhandle))
	if !ok {
		return toJSONCString(env, jniFetchWallpaperResponse{Ok: false, Error: "tunnel stopped"})
	}
	knownHash := fromJString(env, jknownHash)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	snap, unchanged, err := v.(*tunnel.ClientSession).FetchWallpaper(ctx, knownHash)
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
	timeout := time.Duration(req.PunchTimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 2800 * time.Millisecond
	}
	dialTimeout := time.Duration(req.DialTimeoutMs) * time.Millisecond
	maxTotalTimeout := time.Duration(req.MaxTotalTimeoutMs) * time.Millisecond

	dialCtx, finishDialSlot, acquired := roomDialCoord.Acquire(req.Room, context.Background(), true)
	if !acquired {
		return toJSONCString(env, jniStartResponse{Ok: false, Error: "拨号调度已取消"})
	}
	keepSessionCtx := false
	defer func() {
		finishDialSlot(keepSessionCtx)
	}()

	sess, err := tunnel.StartClient(dialCtx, tunnel.ClientConfig{
		ServerAddr:             srvAddr,
		RelayServers:           req.RelayServers,
		Room:                   req.Room,
		Token:                  req.Token,
		ServerToken:            req.ServerToken,
		Mode:                   req.Mode,
		PreferredRoute:         req.PreferredRoute,
		PreferredAddr:          req.PreferredAddr,
		AllowRelayFallback:     req.AllowRelayFallback,
		DisableAutoRelaySwitch: req.AutoSwitchRelay != nil && !*req.AutoSwitchRelay,
		AggressivePunch:        req.AggressivePunch != nil && *req.AggressivePunch && req.Mode == tunnel.ModeP2P,
		PunchTimeout:           timeout,
		DialTimeout:            dialTimeout,
		MaxTotalTimeout:        maxTotalTimeout,
		SkipUnreachableRelays:  req.SkipUnreachableRelays,
		IdentityDir:            req.IdentityDir,
		PeerFingerprint:        req.PeerFingerprint,
		DeviceName:             req.DeviceName,
		DeviceType:             req.DeviceType,
		PortForwardRules:       req.PortForwards,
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

	h := handleSeq.Add(1)
	sessions.Store(h, sess)
	if roomKey := strings.TrimSpace(req.Room); roomKey != "" {
		roomDialMu.Lock()
		sessionRooms[h] = roomKey
		roomDialMu.Unlock()
	}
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
		ServerAddrs:      st.ServerAddrs,
		RelayServers:     st.RelayServers,
		RelayDisabled:    st.RelayDisabled,
	})
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeGetStatusJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeGetStatusJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong) C.jstring {
	v, ok := sessions.Load(int64(jhandle))
	if !ok {
		return toJSONCString(env, tunnel.TunnelStatus{Connected: false, Error: "tunnel stopped"})
	}
	sess := v.(*tunnel.ClientSession)
	return toJSONCString(env, sess.Status())
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetAutoSwitchRelay
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetAutoSwitchRelay(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jenabled C.jboolean) {
	if v, ok := sessions.Load(int64(jhandle)); ok {
		v.(*tunnel.ClientSession).SetAutoSwitchRelay(jenabled != 0)
	}
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetAggressivePunch
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetAggressivePunch(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jenabled C.jboolean) {
	if v, ok := sessions.Load(int64(jhandle)); ok && v != nil {
		v.(*tunnel.ClientSession).SetAggressivePunch(jenabled != 0)
	}
}

type jniDebugNetemResponse struct {
	Ok     bool   `json:"ok"`
	Preset string `json:"preset,omitempty"`
	Error  string `json:"error,omitempty"`
}

//export Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetDebugNetemJson
func Java_com_ldq_rdp_tunnel_NativeTunnel_nativeSetDebugNetemJson(env *C.JNIEnv, cls C.jclass, jhandle C.jlong, jspec C.jstring) C.jstring {
	spec := fromJString(env, jspec)
	v, ok := sessions.Load(int64(jhandle))
	if !ok {
		return toJSONCString(env, jniDebugNetemResponse{Ok: false, Error: "tunnel stopped"})
	}
	prof, err := v.(*tunnel.ClientSession).SetDebugNetem(spec)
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
	v, ok := sessions.Load(int64(jhandle))
	if !ok {
		return toJSONCString(env, jniPortForwardsResponse{Ok: false, Error: "tunnel stopped"})
	}
	var rules []tunnel.PortForwardRule
	if strings.TrimSpace(rulesJSON) != "" {
		if err := json.Unmarshal([]byte(rulesJSON), &rules); err != nil {
			return toJSONCString(env, jniPortForwardsResponse{Ok: false, Error: "端口转发规则解析失败: " + err.Error()})
		}
	}
	sess := v.(*tunnel.ClientSession)
	statuses, err := sess.SetPortForwardRules(rules)
	if err != nil {
		return toJSONCString(env, jniPortForwardsResponse{Ok: false, Statuses: statuses, Error: err.Error()})
	}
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
	v, ok := sessions.Load(int64(jhandle))
	if !ok {
		return toJSONCString(env, jniFileOpResponse{Ok: false, Error: "tunnel stopped"})
	}
	var req jniFileOpRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return toJSONCString(env, jniFileOpResponse{Ok: false, Error: "文件操作参数解析失败: " + err.Error()})
	}
	sess := v.(*tunnel.ClientSession)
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
	roomDialMu.Lock()
	delete(sessionRooms, int64(jhandle))
	roomDialMu.Unlock()
	if v, ok := sessions.LoadAndDelete(int64(jhandle)); ok {
		_ = v.(*tunnel.ClientSession).Close()
	}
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
