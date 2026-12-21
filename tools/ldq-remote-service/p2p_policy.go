package tunnel

import "strings"

const (
	// IdlePrewarmOff disables background idle standby pre-warming for a device.
	IdlePrewarmOff = "off"
	// IdlePrewarmLan allows only LAN / overlay direct pre-warming with zero WAN, zero relay,
	// zero STUN probing, and zero multi-port punching.
	IdlePrewarmLan = "lan"
	// IdlePrewarmFull enables background pre-warming and relay-to-P2P upgrades across all networks;
	// exact punching intensity is governed strictly by PunchStrength.
	IdlePrewarmFull = "full"
)

const (
	// PunchStrengthAuto automatically adapts based on metered network state and dual-stack public IPv6:
	// - metered/cellular -> capped at gentle
	// - unmetered + both peers have public IPv6 -> prioritize IPv6, fallback capped at gentle
	// - unmetered + not both public IPv6 -> full aggressive
	PunchStrengthAuto = "auto"
	// PunchStrengthGentle allows on-demand domestic STUN and reduced-rate / smaller-span port punching
	// (250 pps, 1 round) during active sessions without escalating to full aggressive.
	PunchStrengthGentle = "gentle"
	// PunchStrengthAggressive tries gentle first and automatically escalates to full aggressive
	// regardless of metered/cellular state or IPv6 availability (explicit user choice).
	PunchStrengthAggressive = "aggressive"
	// PunchStrengthNone is an internal effective result indicating STUN and multi-port punching are skipped.
	PunchStrengthNone = "none"
)

const (
	// MeteredModeAuto detects cellular / metered hotspot connections automatically.
	MeteredModeAuto = "auto"
	// MeteredModeOn forces cellular / hotspot conservative behavior.
	MeteredModeOn = "on"
	// MeteredModeOff disables automatic metered throttling.
	MeteredModeOff = "off"
)

// NormalizeIdlePrewarmMode canonicalizes a per-device idle prewarm setting, defaulting to "lan".
func NormalizeIdlePrewarmMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case IdlePrewarmOff, "none", "disabled", "false":
		return IdlePrewarmOff
	case IdlePrewarmFull, "aggressive", "all":
		return IdlePrewarmFull
	case IdlePrewarmLan, "light", "local":
		return IdlePrewarmLan
	default:
		return IdlePrewarmLan
	}
}

// NormalizePunchStrength canonicalizes a per-device punch capability setting.
// When raw is empty and legacyAggressive is false, PunchStrengthNone is returned to preserve
// legacy callers that explicitly disable multi-port punching.
func NormalizePunchStrength(raw string, legacyAggressive bool) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PunchStrengthAuto:
		return PunchStrengthAuto
	case PunchStrengthGentle, "medium", "moderate", "balanced", "standard", "normal", "low", "off", "false":
		return PunchStrengthGentle
	case PunchStrengthAggressive, "high", "full", "strong", "true":
		return PunchStrengthAggressive
	default:
		if !legacyAggressive {
			return PunchStrengthNone
		}
		return PunchStrengthAuto
	}
}

// NormalizeMeteredMode canonicalizes the global cellular/hotspot conservative mode preference.
func NormalizeMeteredMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case MeteredModeOn, "true", "always", "1":
		return MeteredModeOn
	case MeteredModeOff, "false", "never", "0":
		return MeteredModeOff
	default:
		return MeteredModeAuto
	}
}

// EffectivePunchStrength computes the runtime punch strength after applying the idle prewarm
// gate and the selected PunchStrength policy (which alone determines punching intensity).
func EffectivePunchStrength(rawStrength string, legacyAggressive, idleStandby, metered bool, rawPrewarmMode string, bothHavePublicV6 bool) string {
	strength := NormalizePunchStrength(rawStrength, legacyAggressive)
	if strength == PunchStrengthNone {
		return PunchStrengthNone
	}
	if idleStandby && NormalizeIdlePrewarmMode(rawPrewarmMode) != IdlePrewarmFull {
		return PunchStrengthNone
	}
	switch strength {
	case PunchStrengthGentle:
		return PunchStrengthGentle
	case PunchStrengthAggressive:
		return PunchStrengthAggressive
	default: // PunchStrengthAuto
		if metered || bothHavePublicV6 {
			return PunchStrengthGentle
		}
		return PunchStrengthAggressive
	}
}
