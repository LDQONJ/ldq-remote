package tunnel

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

type DeviceIdentity struct {
	TLSCert     tls.Certificate
	LeafDER     []byte
	Fingerprint string // 64-char uppercase hex SHA-256 of LeafDER
}

type persistedIdentityJSON struct {
	CertPEM string `json:"certPem"`
	KeyPEM  string `json:"keyPem"`
}

var (
	legacyUserConfigMigrateOnce sync.Once
	legacyProgDataMigrateOnce   sync.Once
)

func DefaultStateDir() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		targetDir := filepath.Join(dir, "ldq-remote")
		legacyDir := filepath.Join(dir, "ldq-tunnel")
		legacyUserConfigMigrateOnce.Do(func() {
			migrateLegacyStateDir(legacyDir, targetDir)
		})
		return targetDir
	}
	return filepath.Join(os.TempDir(), "ldq-remote")
}

func migrateLegacyProgDataOnce(legacyDir, targetDir string) {
	legacyProgDataMigrateOnce.Do(func() {
		migrateLegacyStateDir(legacyDir, targetDir)
	})
}

// migrateLegacyStateDir performs a non-destructive one-time copy of persisted identity,
// pairing allowlist, and service config files from a legacy ldq-tunnel directory into ldq-remote.
func migrateLegacyStateDir(legacyDir, targetDir string) {
	if legacyDir == "" || targetDir == "" || filepath.Clean(legacyDir) == filepath.Clean(targetDir) {
		return
	}
	entries, err := os.ReadDir(legacyDir)
	if err != nil || len(entries) == 0 {
		return
	}
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(strings.ToLower(name), ".tmp") {
			continue
		}
		dstPath := filepath.Join(targetDir, name)
		if _, err := os.Stat(dstPath); err == nil {
			continue
		}
		srcPath := filepath.Join(legacyDir, name)
		data, err := os.ReadFile(srcPath)
		if err != nil {
			continue
		}
		if name == serviceConfigFileName {
			if rewritten, ok := rewriteLegacyServiceConfigStateDir(data, legacyDir, targetDir); ok {
				data = rewritten
			}
		}
		perm := os.FileMode(0o600)
		if info, sErr := entry.Info(); sErr == nil && info.Mode().Perm() != 0 {
			perm = info.Mode().Perm()
		}
		_ = os.WriteFile(dstPath, data, perm)
	}
}

func rewriteLegacyServiceConfigStateDir(raw []byte, legacyDir, targetDir string) ([]byte, bool) {
	var cfg ServiceConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, false
	}
	if strings.TrimSpace(cfg.StateDir) != "" &&
		strings.EqualFold(filepath.Clean(cfg.StateDir), filepath.Clean(legacyDir)) {
		cfg.StateDir = targetDir
		out, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return nil, false
		}
		return append(out, '\n'), true
	}
	return nil, false
}

func restrictIdentityFile(filePath string) error {
	if strings.EqualFold(filepath.Base(filePath), "client_identity.json") {
		return RestrictFileToCurrentUserAndAdmins(filePath)
	}
	return RestrictFileToServiceAdmins(filePath)
}

func LoadOrCreateIdentity(filePath string, commonName string) (*DeviceIdentity, error) {
	if filePath != "" {
		data, err := os.ReadFile(filePath)
		if err == nil {
			var persisted persistedIdentityJSON
			if json.Unmarshal(data, &persisted) == nil && persisted.CertPEM != "" && persisted.KeyPEM != "" {
				if id, parseErr := parseIdentityFromPEM([]byte(persisted.CertPEM), []byte(persisted.KeyPEM)); parseErr == nil {
					return id, nil
				}
			}
		} else if IsAccessDeniedError(err) {
			return nil, fmt.Errorf("无权读取身份证书文件 %s: %w", filePath, err)
		}
	}

	certPEM, keyPEM, err := generateSelfSignedECDSA(commonName)
	if err != nil {
		return nil, err
	}
	id, err := parseIdentityFromPEM(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}

	if filePath != "" {
		_ = os.MkdirAll(filepath.Dir(filePath), 0o700)
		blob, _ := json.MarshalIndent(persistedIdentityJSON{
			CertPEM: string(certPEM),
			KeyPEM:  string(keyPEM),
		}, "", "  ")
		tmpPath := filePath + ".tmp"
		if wErr := os.WriteFile(tmpPath, blob, 0o600); wErr == nil {
			_ = restrictIdentityFile(tmpPath)
			if rErr := os.Rename(tmpPath, filePath); rErr != nil {
				_ = os.Remove(filePath)
				_ = os.Rename(tmpPath, filePath)
			}
			_ = restrictIdentityFile(filePath)
		}
	}
	return id, nil
}

func writeProtectedStateFile(filePath string, content []byte, restrictFn func(string) error) error {
	if filePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o700); err != nil {
		return err
	}
	tmpPath := filePath + ".tmp"
	if err := os.WriteFile(tmpPath, content, 0o600); err != nil {
		return err
	}
	if restrictFn != nil {
		_ = restrictFn(tmpPath)
	}
	if rErr := os.Rename(tmpPath, filePath); rErr != nil {
		_ = os.Remove(filePath)
		if rErr2 := os.Rename(tmpPath, filePath); rErr2 != nil {
			_ = os.Remove(tmpPath)
			return rErr2
		}
	}
	if restrictFn != nil {
		_ = restrictFn(filePath)
	}
	return nil
}

func GenerateRandomHostTokenHex() (string, error) {
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(rnd[:]), nil
}

func LoadOrCreateHostToken(filePath string) (string, error) {
	if filePath != "" {
		raw, err := os.ReadFile(filePath)
		if err == nil {
			tok := strings.TrimSpace(string(raw))
			if len(tok) >= 12 {
				return tok, nil
			}
		} else if IsAccessDeniedError(err) {
			return "", fmt.Errorf("无权读取主机密钥文件 %s: %w", filePath, err)
		}
	}
	tok, err := GenerateRandomHostTokenHex()
	if err != nil {
		return "", err
	}
	if err := writeProtectedStateFile(filePath, []byte(tok+"\n"), RestrictFileToServiceAdmins); err != nil {
		return tok, err
	}
	return tok, nil
}

func parseIdentityFromPEM(certPEM, keyPEM []byte) (*DeviceIdentity, error) {
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	if len(tlsCert.Certificate) == 0 {
		return nil, errors.New("empty certificate chain")
	}
	leafDER := tlsCert.Certificate[0]
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		return nil, err
	}
	tlsCert.Leaf = leaf
	return &DeviceIdentity{
		TLSCert:     tlsCert,
		LeafDER:     leafDER,
		Fingerprint: CertFingerprint(leafDER),
	}, nil
}

func generateSelfSignedECDSA(commonName string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    now.Add(-1 * time.Hour),
		NotAfter:     now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}

func CertFingerprint(rawDER []byte) string {
	sum := sha256.Sum256(rawDER)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func NormalizeFingerprint(fp string) string {
	var b strings.Builder
	b.Grow(len(fp))
	for _, r := range fp {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			b.WriteRune(r)
		}
	}
	return strings.ToUpper(b.String())
}

func ShortFingerprint(fp string) string {
	norm := NormalizeFingerprint(fp)
	if len(norm) <= 12 {
		return norm
	}
	return norm[:6] + "..." + norm[len(norm)-6:]
}

func VerifyLeafCertificate(rawCerts [][]byte) (*x509.Certificate, string, error) {
	if len(rawCerts) == 0 {
		return nil, "", errors.New("对端未提供身份证书")
	}
	leaf, err := x509.ParseCertificate(rawCerts[0])
	if err != nil {
		return nil, "", fmt.Errorf("解析对端证书失败: %w", err)
	}
	now := time.Now()
	if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		return nil, "", errors.New("对端证书已过期或尚未生效")
	}
	if err := leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature); err != nil {
		return nil, "", fmt.Errorf("对端自签名证书签名无效: %w", err)
	}
	return leaf, CertFingerprint(rawCerts[0]), nil
}

// AuthorizedClientRecord persists metadata for an authorized peer device.
type AuthorizedClientRecord struct {
	Fingerprint         string `json:"fingerprint"`
	Name                string `json:"name,omitempty"`
	DeviceType          string `json:"deviceType,omitempty"` // "" (auto) | "pc" | "tablet" | "mobile"
	PairedAtMs          int64  `json:"pairedAtMs,omitempty"`
	LastSeenMs          int64  `json:"lastSeenMs,omitempty"`
	ControlDenied       bool   `json:"controlDenied,omitempty"`
	PeerHostFingerprint string `json:"peerHostFingerprint,omitempty"`
}

// NormalizeDeviceType maps a raw device type identifier into "", "pc", "tablet", or "mobile".
func NormalizeDeviceType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "pc", "desktop", "windows", "laptop", "computer", "workstation", "mac", "电脑":
		return "pc"
	case "tablet", "pad", "平板":
		return "tablet"
	case "mobile", "phone", "android", "手机":
		return "mobile"
	default:
		return ""
	}
}

var (
	pcExactHostNames = map[string]bool{
		"huawei":    true,
		"lenovo":    true,
		"asus":      true,
		"dell":      true,
		"hp":        true,
		"acer":      true,
		"msi":       true,
		"gigabyte":  true,
		"razer":     true,
		"alienware": true,
		"pc":        true,
		"win":       true,
	}
	pcPrefixHints = []string{
		"desktop-", "laptop-", "win-", "win10-", "win11-", "rog-", "rog ",
	}
	pcSubstringHints = []string{
		"-pc", "_pc", " pc", "-win", "_win", "workstation", "computer",
		"macbook", "imac", "thinkpad", "surface", "matebook", "magicbook", "legion",
		"电脑", "台式", "笔记本", "主机", "工作站",
	}
	tabletSubstringHints = []string{
		"ipad", "tablet", "matepad", "sm-x", "sm-t", "sm-p", "平板",
	}
	tabletWordHints = []string{
		"pad", "tab",
	}
)

func hasDelimitedWord(s, word string) bool {
	if s == word {
		return true
	}
	for _, sep := range []string{" ", "-", "_", "/"} {
		if strings.HasPrefix(s, word+sep) || strings.HasSuffix(s, sep+word) || strings.Contains(s, sep+word+sep) {
			return true
		}
	}
	return false
}

// ResolveClientDeviceType returns an explicit type when valid, or infers "pc", "tablet", or "mobile" from name.
func ResolveClientDeviceType(name, explicitType string) string {
	if norm := NormalizeDeviceType(explicitType); norm != "" {
		return norm
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return "mobile"
	}
	for _, hint := range tabletSubstringHints {
		if strings.Contains(lower, hint) {
			return "tablet"
		}
	}
	for _, w := range tabletWordHints {
		if hasDelimitedWord(lower, w) {
			return "tablet"
		}
	}
	if pcExactHostNames[lower] {
		return "pc"
	}
	for _, prefix := range pcPrefixHints {
		if strings.HasPrefix(lower, prefix) {
			return "pc"
		}
	}
	for _, hint := range pcSubstringHints {
		if strings.Contains(lower, hint) {
			return "pc"
		}
	}
	if hasDelimitedWord(lower, "desktop") || hasDelimitedWord(lower, "laptop") {
		return "pc"
	}
	return "mobile"
}

func SanitizeDeviceName(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if r == '\r' || r == '\n' || r == '\t' || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		if b.Len() >= 64 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func DefaultHostDisplayName() string {
	hn, err := os.Hostname()
	trimmed := strings.TrimSpace(hn)
	if err != nil || trimmed == "" || (runtime.GOOS == "android" && strings.EqualFold(trimmed, "localhost")) {
		if runtime.GOOS == "android" {
			return "Android 设备"
		}
		if runtime.GOOS == "darwin" {
			return "Mac 主机"
		}
		return "Windows 主机"
	}
	return SanitizeDeviceName(trimmed)
}

// TrustedClientStore persists pinned client SHA-256 certificate fingerprints and friendly device names.
type TrustedClientStore struct {
	mu       sync.RWMutex
	filePath string
	static   map[string]bool
	dynamic  map[string]AuthorizedClientRecord
}

func NewTrustedClientStore(filePath string, staticList []string) *TrustedClientStore {
	s := &TrustedClientStore{
		filePath: filePath,
		static:   make(map[string]bool),
		dynamic:  make(map[string]AuthorizedClientRecord),
	}
	for _, item := range staticList {
		norm := NormalizeFingerprint(item)
		if len(norm) == 64 {
			s.static[norm] = true
		}
	}
	s.loadDynamicLocked()
	return s
}

func (s *TrustedClientStore) Reload() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dynamic = make(map[string]AuthorizedClientRecord)
	s.loadDynamicLocked()
}

func (s *TrustedClientStore) loadDynamicLocked() {
	if s.filePath == "" {
		return
	}
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		return
	}

	var recs []AuthorizedClientRecord
	if json.Unmarshal(raw, &recs) == nil {
		validStruct := len(recs) == 0
		for _, rec := range recs {
			norm := NormalizeFingerprint(rec.Fingerprint)
			if len(norm) == 64 {
				rec.Fingerprint = norm
				rec.Name = SanitizeDeviceName(rec.Name)
				rec.DeviceType = NormalizeDeviceType(rec.DeviceType)
				s.dynamic[norm] = rec
				validStruct = true
			}
		}
		if validStruct {
			return
		}
	}

	// Backward compatibility with legacy []string fingerprint lists.
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		for _, item := range list {
			norm := NormalizeFingerprint(item)
			if len(norm) == 64 {
				s.dynamic[norm] = AuthorizedClientRecord{Fingerprint: norm}
			}
		}
	}
}

func (s *TrustedClientStore) HasStaticAllowlist() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.static) > 0
}

func (s *TrustedClientStore) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	merged := make(map[string]struct{}, len(s.static)+len(s.dynamic))
	for k := range s.static {
		merged[k] = struct{}{}
	}
	for k := range s.dynamic {
		merged[k] = struct{}{}
	}
	return len(merged)
}

func (s *TrustedClientStore) IsAllowed(fp string) bool {
	norm := NormalizeFingerprint(fp)
	if len(norm) != 64 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.static[norm] || s.dynamic[norm].Fingerprint != ""
}

// IsControlAllowed reports whether an authorized peer is currently allowed to start control,
// file transfer, port forwarding, or session kick actions against this host.
func (s *TrustedClientStore) IsControlAllowed(fp string) bool {
	norm := NormalizeFingerprint(fp)
	if len(norm) != 64 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if rec, ok := s.dynamic[norm]; ok {
		return !rec.ControlDenied
	}
	return s.static[norm]
}

// IsControlDenied reports whether a dynamically tracked peer has been explicitly blocked from control.
func (s *TrustedClientStore) IsControlDenied(fp string) bool {
	norm := NormalizeFingerprint(fp)
	if len(norm) != 64 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.dynamic[norm]
	return ok && rec.ControlDenied
}

// SetControlAllowed updates whether an already-trusted peer is permitted to control this host.
func (s *TrustedClientStore) SetControlAllowed(fp string, allowed bool) bool {
	norm := NormalizeFingerprint(fp)
	if len(norm) != 64 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.dynamic[norm]; ok {
		if rec.ControlDenied == !allowed {
			return true
		}
		rec.ControlDenied = !allowed
		s.dynamic[norm] = rec
		s.persistDynamicLocked()
		return true
	}
	if s.static[norm] {
		s.dynamic[norm] = AuthorizedClientRecord{
			Fingerprint:   norm,
			PairedAtMs:    time.Now().UnixMilli(),
			ControlDenied: !allowed,
		}
		s.persistDynamicLocked()
		return true
	}
	return false
}

// DeniedClientShortFPs returns sorted unique short fingerprints of trusted peers currently blocked from control.
func (s *TrustedClientStore) DeniedClientShortFPs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.dynamic) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(s.dynamic))
	var out []string
	for norm, rec := range s.dynamic {
		if !rec.ControlDenied {
			continue
		}
		shortFP := normalizeShortStatusFP(norm)
		if shortFP == "" {
			continue
		}
		if _, dup := seen[shortFP]; dup {
			continue
		}
		seen[shortFP] = struct{}{}
		out = append(out, shortFP)
	}
	sort.Strings(out)
	return out
}

// PinOrUpdatePeer stores or refreshes a peer's dynamic trust entry, reverse host fingerprint, and control permission.
func (s *TrustedClientStore) PinOrUpdatePeer(fp, deviceName, deviceType, peerHostFP string, allowControl bool) bool {
	norm := NormalizeFingerprint(fp)
	if len(norm) != 64 {
		return false
	}
	cleanName := SanitizeDeviceName(deviceName)
	cleanType := NormalizeDeviceType(deviceType)
	cleanPeerHostFP := NormalizeFingerprint(peerHostFP)
	if len(cleanPeerHostFP) != 64 {
		cleanPeerHostFP = ""
	}
	nowMs := time.Now().UnixMilli()

	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.dynamic[norm]; ok {
		if cleanName != "" {
			existing.Name = cleanName
		}
		if cleanType != "" {
			existing.DeviceType = cleanType
		}
		if cleanPeerHostFP != "" {
			existing.PeerHostFingerprint = cleanPeerHostFP
		}
		if existing.PairedAtMs <= 0 {
			existing.PairedAtMs = nowMs
		}
		existing.ControlDenied = !allowControl
		s.dynamic[norm] = existing
		s.persistDynamicLocked()
		return true
	}
	s.dynamic[norm] = AuthorizedClientRecord{
		Fingerprint:         norm,
		Name:                cleanName,
		DeviceType:          cleanType,
		PairedAtMs:          nowMs,
		ControlDenied:       !allowControl,
		PeerHostFingerprint: cleanPeerHostFP,
	}
	s.persistDynamicLocked()
	return true
}

const (
	defaultRoomHostPrefixMaxRunes = 24
	defaultRoomFingerprintChars   = 8
)

func HostIdentityFilePath(stateDir string) string {
	return filepath.Join(stateDir, "host_identity.json")
}

func HostTokenFilePath(stateDir string) string {
	return filepath.Join(stateDir, "host.token")
}

func HostRoomFilePath(stateDir string) string {
	return filepath.Join(stateDir, "host_room")
}

func AuthorizedClientsFilePath(stateDir string) string {
	return filepath.Join(stateDir, "authorized_clients.json")
}

func sanitizeRoomHostPrefix(rawHost string) string {
	src := strings.TrimSpace(rawHost)
	if src == "" {
		if hn, err := os.Hostname(); err == nil {
			src = strings.TrimSpace(hn)
		}
	}
	if runtime.GOOS == "android" && strings.EqualFold(src, "localhost") {
		src = "android"
	}
	var b strings.Builder
	lastDash := true // Skip leading dashes.
	runes := 0
	for _, r := range src {
		if runes >= defaultRoomHostPrefixMaxRunes {
			break
		}
		if r >= 'A' && r <= 'Z' {
			r = 'a' + (r - 'A')
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastDash = false
			runes++
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
			runes++
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		if runtime.GOOS == "android" {
			return "android"
		}
		return "win-pc"
	}
	return slug
}

// FormatDefaultRoom builds a deterministic, collision-resistant default room identifier
// in "<hostname>-<fingerprint-prefix>" format using the leading 8 hex characters of the
// host public-key SHA-256 fingerprint.
func FormatDefaultRoom(hostName, fingerprint string) string {
	prefix := sanitizeRoomHostPrefix(hostName)
	fpPrefix := defaultRoomFingerprintPrefix(fingerprint)
	if fpPrefix == "" {
		return prefix
	}
	return prefix + "-" + fpPrefix
}

func sanitizePersistedRoom(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func defaultRoomFingerprintPrefix(fingerprint string) string {
	normFP := NormalizeFingerprint(fingerprint)
	if len(normFP) == 0 {
		return ""
	}
	n := defaultRoomFingerprintChars
	if len(normFP) < n {
		n = len(normFP)
	}
	return strings.ToLower(normFP[:n])
}

func isLegacyGenericDefaultRoom(persistedRoom, fingerprint string) bool {
	fpPrefix := defaultRoomFingerprintPrefix(fingerprint)
	if fpPrefix == "" {
		return false
	}
	if strings.EqualFold(persistedRoom, "localhost-"+fpPrefix) {
		return true
	}
	return runtime.GOOS == "android" && strings.EqualFold(persistedRoom, "android-"+fpPrefix)
}

// LoadOrCreateHostRoom returns the host's persisted default room identifier from host_room under
// stateDir, or derives "<hostname>-<fp[:8]>" from hostNameHint (falling back to os.Hostname()) and
// the persistent host identity on first initialization. Legacy "localhost-<fp[:8]>" rooms on
// sandboxed environments (such as Android) are upgraded automatically once a real device name is known.
func LoadOrCreateHostRoom(stateDir string, hostNameHint ...string) (string, *DeviceIdentity, error) {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = DefaultStateDir()
	}
	hint := ""
	if len(hostNameHint) > 0 {
		hint = SanitizeDeviceName(hostNameHint[0])
	}

	roomPath := HostRoomFilePath(dir)
	if rawRoom, err := os.ReadFile(roomPath); err == nil {
		if persistedRoom := sanitizePersistedRoom(string(rawRoom)); persistedRoom != "" {
			id, idErr := LoadOrCreateIdentity(HostIdentityFilePath(dir), "ldq-rdp-host-"+persistedRoom)
			if idErr == nil && id != nil && hint != "" &&
				!strings.EqualFold(hint, "localhost") &&
				isLegacyGenericDefaultRoom(persistedRoom, id.Fingerprint) &&
				sanitizeRoomHostPrefix(hint) != "localhost" {
				upgraded := FormatDefaultRoom(hint, id.Fingerprint)
				if upgraded != "" && !strings.EqualFold(upgraded, persistedRoom) {
					_ = writeProtectedStateFile(roomPath, []byte(upgraded+"\n"), RestrictFileToServiceAdmins)
					return upgraded, id, nil
				}
			}
			return persistedRoom, id, idErr
		}
	} else if IsAccessDeniedError(err) {
		return "", nil, fmt.Errorf("无权读取主机房间文件 %s: %w", roomPath, err)
	}

	id, err := LoadOrCreateIdentity(HostIdentityFilePath(dir), "ldq-rdp-host")
	if err != nil {
		return "", nil, err
	}
	room := FormatDefaultRoom(hint, id.Fingerprint)
	if wErr := writeProtectedStateFile(roomPath, []byte(room+"\n"), RestrictFileToServiceAdmins); wErr != nil {
		return room, id, fmt.Errorf("持久化主机房间标识失败 (%s): %w", roomPath, wErr)
	}
	return room, id, nil
}

// LoadOrCreateHostConfig loads (or initializes) the host identity fingerprint, room identifier,
// and persistent room token from stateDir so settings UIs can display and copy them even offline.
func LoadOrCreateHostConfig(stateDir string, hostNameHint ...string) (room, token, fingerprint string, err error) {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = DefaultStateDir()
	}
	hint := ""
	if len(hostNameHint) > 0 {
		hint = SanitizeDeviceName(hostNameHint[0])
	}
	resolvedRoom, id, rErr := LoadOrCreateHostRoom(dir, hint)
	if rErr != nil {
		return "", "", "", rErr
	}
	resolvedTok, tErr := LoadOrCreateHostToken(HostTokenFilePath(dir))
	if tErr != nil {
		return resolvedRoom, "", id.Fingerprint, tErr
	}
	return resolvedRoom, resolvedTok, id.Fingerprint, nil
}

// SaveHostConfig validates and atomically persists custom room/token overrides to stateDir.
// Passing an empty room resets to "<deviceName>-<fp[:8]>"; passing an empty token generates a new random key.
func SaveHostConfig(stateDir, hostNameHint, rawRoom, rawToken string) (savedRoom, savedToken, fingerprint string, err error) {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = DefaultStateDir()
	}
	hint := SanitizeDeviceName(hostNameHint)
	id, idErr := LoadOrCreateIdentity(HostIdentityFilePath(dir), "ldq-rdp-host")
	if idErr != nil {
		return "", "", "", idErr
	}
	cleanRoom := sanitizePersistedRoom(rawRoom)
	if cleanRoom == "" {
		cleanRoom = FormatDefaultRoom(hint, id.Fingerprint)
	}
	cleanTok := strings.TrimSpace(rawToken)
	if cleanTok == "" {
		genTok, gErr := GenerateRandomHostTokenHex()
		if gErr != nil {
			return "", "", id.Fingerprint, gErr
		}
		cleanTok = genTok
	} else if len(cleanTok) < 12 {
		return "", "", id.Fingerprint, fmt.Errorf("房间密钥至少需要 12 位字符（建议 16 位以上）")
	}

	if wErr := writeProtectedStateFile(HostRoomFilePath(dir), []byte(cleanRoom+"\n"), RestrictFileToServiceAdmins); wErr != nil {
		return "", "", id.Fingerprint, fmt.Errorf("保存房间标识失败: %w", wErr)
	}
	if wErr := writeProtectedStateFile(HostTokenFilePath(dir), []byte(cleanTok+"\n"), RestrictFileToServiceAdmins); wErr != nil {
		return "", "", id.Fingerprint, fmt.Errorf("保存房间密钥失败: %w", wErr)
	}
	return cleanRoom, cleanTok, id.Fingerprint, nil
}

func (s *TrustedClientStore) StaticList() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.static))
	for k := range s.static {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *TrustedClientStore) DynamicList() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.dynamic))
	for k := range s.dynamic {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *TrustedClientStore) DynamicRecords() map[string]AuthorizedClientRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]AuthorizedClientRecord, len(s.dynamic))
	for k, v := range s.dynamic {
		out[k] = v
	}
	return out
}

func (s *TrustedClientStore) Pin(fp string) bool {
	return s.PinWithDeviceMeta(fp, "", "")
}

func (s *TrustedClientStore) PinWithMetadata(fp, deviceName string) bool {
	return s.PinWithDeviceMeta(fp, deviceName, "")
}

func (s *TrustedClientStore) PinWithDeviceMeta(fp, deviceName, deviceType string) bool {
	norm := NormalizeFingerprint(fp)
	if len(norm) != 64 {
		return false
	}
	cleanName := SanitizeDeviceName(deviceName)
	cleanType := NormalizeDeviceType(deviceType)
	nowMs := time.Now().UnixMilli()

	s.mu.Lock()
	defer s.mu.Unlock()
	existing, hasDyn := s.dynamic[norm]
	isStatic := s.static[norm]
	if hasDyn || isStatic {
		changed := false
		if cleanName != "" && existing.Name != cleanName {
			existing.Name = cleanName
			changed = true
		}
		if cleanType != "" && existing.DeviceType != cleanType {
			existing.DeviceType = cleanType
			changed = true
		}
		if changed {
			existing.Fingerprint = norm
			if existing.PairedAtMs == 0 {
				existing.PairedAtMs = nowMs
			}
			s.dynamic[norm] = existing
			s.persistDynamicLocked()
		}
		return false
	}

	s.dynamic[norm] = AuthorizedClientRecord{
		Fingerprint: norm,
		Name:        cleanName,
		DeviceType:  cleanType,
		PairedAtMs:  nowMs,
	}
	s.persistDynamicLocked()
	return true
}

func (s *TrustedClientStore) Rename(fp, newName string) bool {
	return s.UpdateMetadata(fp, newName, "", false)
}

func (s *TrustedClientStore) UpdateMetadata(fp, newName, deviceType string, updateType bool) bool {
	norm := NormalizeFingerprint(fp)
	cleanName := SanitizeDeviceName(newName)
	if len(norm) != 64 || cleanName == "" {
		return false
	}
	cleanType := NormalizeDeviceType(deviceType)
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, hasDyn := s.dynamic[norm]
	if !hasDyn && !s.static[norm] {
		return false
	}
	existing.Fingerprint = norm
	existing.Name = cleanName
	if updateType {
		existing.DeviceType = cleanType
	}
	if existing.PairedAtMs == 0 {
		existing.PairedAtMs = time.Now().UnixMilli()
	}
	s.dynamic[norm] = existing
	s.persistDynamicLocked()
	return true
}

func (s *TrustedClientStore) TouchLastSeen(fp string) {
	norm := NormalizeFingerprint(fp)
	if len(norm) != 64 {
		return
	}
	nowMs := time.Now().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, hasDyn := s.dynamic[norm]
	if !hasDyn && !s.static[norm] {
		return
	}
	if existing.LastSeenMs > 0 && nowMs-existing.LastSeenMs < 60*1000 {
		return
	}
	existing.Fingerprint = norm
	existing.LastSeenMs = nowMs
	s.dynamic[norm] = existing
	s.persistDynamicLocked()
}

func (s *TrustedClientStore) Unpin(fp string) bool {
	norm := NormalizeFingerprint(fp)
	if len(norm) != 64 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.dynamic[norm]; !ok {
		return false
	}
	delete(s.dynamic, norm)
	s.persistDynamicLocked()
	return true
}

func (s *TrustedClientStore) persistDynamicLocked() {
	if s.filePath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.filePath), 0o700)
	list := make([]AuthorizedClientRecord, 0, len(s.dynamic))
	for _, rec := range s.dynamic {
		list = append(list, rec)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].PairedAtMs != list[j].PairedAtMs {
			return list[i].PairedAtMs > list[j].PairedAtMs
		}
		return list[i].Fingerprint < list[j].Fingerprint
	})
	blob, _ := json.MarshalIndent(list, "", "  ")
	tmpPath := s.filePath + ".tmp"
	if err := os.WriteFile(tmpPath, blob, 0o600); err == nil {
		_ = RestrictFileToServiceAdmins(tmpPath)
		if rErr := os.Rename(tmpPath, s.filePath); rErr != nil {
			_ = os.Remove(s.filePath)
			_ = os.Rename(tmpPath, s.filePath)
		}
		_ = RestrictFileToServiceAdmins(s.filePath)
	}
}
