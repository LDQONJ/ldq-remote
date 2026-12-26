package tunnel

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
)

const (
	macWallpaperKindFile   = "file"
	macWallpaperKindAerial = "aerial"
	macWallpaperKindSolid  = "solid"
)

type macWallpaperCandidate struct {
	Kind     string
	Path     string
	AssetID  string
	SolidRGB [3]uint8
}

// decodeAppleXMLPlist parses an Apple XML 1.0 plist document into Go maps, slices, strings, numbers, booleans, and []byte.
func decodeAppleXMLPlist(raw []byte) (any, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = false

	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "plist" {
			for {
				inner, iErr := dec.Token()
				if iErr != nil {
					if iErr == io.EOF {
						return nil, nil
					}
					return nil, iErr
				}
				switch v := inner.(type) {
				case xml.StartElement:
					return decodeApplePlistNode(dec, v)
				case xml.EndElement:
					if v.Name.Local == "plist" {
						return nil, nil
					}
				}
			}
		} else if ok {
			return decodeApplePlistNode(dec, se)
		}
	}
}

func decodeApplePlistNode(dec *xml.Decoder, start xml.StartElement) (any, error) {
	switch start.Name.Local {
	case "dict":
		out := make(map[string]any)
		var pendingKey string
		hasKey := false
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch el := tok.(type) {
			case xml.StartElement:
				if el.Name.Local == "key" {
					text, tErr := readApplePlistElementText(dec)
					if tErr != nil {
						return nil, tErr
					}
					pendingKey = text
					hasKey = true
					continue
				}
				val, vErr := decodeApplePlistNode(dec, el)
				if vErr != nil {
					return nil, vErr
				}
				if hasKey {
					out[pendingKey] = val
					hasKey = false
				}
			case xml.EndElement:
				if el.Name.Local == "dict" {
					return out, nil
				}
			}
		}

	case "array":
		var out []any
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch el := tok.(type) {
			case xml.StartElement:
				val, vErr := decodeApplePlistNode(dec, el)
				if vErr != nil {
					return nil, vErr
				}
				out = append(out, val)
			case xml.EndElement:
				if el.Name.Local == "array" {
					return out, nil
				}
			}
		}

	case "string", "date":
		return readApplePlistElementText(dec)

	case "integer":
		text, err := readApplePlistElementText(dec)
		if err != nil {
			return nil, err
		}
		n, pErr := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		if pErr != nil {
			return int64(0), nil
		}
		return n, nil

	case "real":
		text, err := readApplePlistElementText(dec)
		if err != nil {
			return nil, err
		}
		f, pErr := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if pErr != nil {
			return float64(0), nil
		}
		return f, nil

	case "true":
		if err := skipApplePlistElement(dec, "true"); err != nil {
			return nil, err
		}
		return true, nil

	case "false":
		if err := skipApplePlistElement(dec, "false"); err != nil {
			return nil, err
		}
		return false, nil

	case "data":
		text, err := readApplePlistElementText(dec)
		if err != nil {
			return nil, err
		}
		compact := strings.Join(strings.Fields(text), "")
		if compact == "" {
			return []byte(nil), nil
		}
		if b, bErr := base64.StdEncoding.DecodeString(compact); bErr == nil {
			return b, nil
		}
		if b, bErr := base64.RawStdEncoding.DecodeString(strings.TrimRight(compact, "=")); bErr == nil {
			return b, nil
		}
		return []byte(nil), nil

	default:
		if err := skipApplePlistElement(dec, start.Name.Local); err != nil {
			return nil, err
		}
		return nil, nil
	}
}

func readApplePlistElementText(dec *xml.Decoder) (string, error) {
	var b strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		switch v := tok.(type) {
		case xml.CharData:
			b.Write(v)
		case xml.StartElement:
			if sErr := skipApplePlistElement(dec, v.Name.Local); sErr != nil {
				return "", sErr
			}
		case xml.EndElement:
			return b.String(), nil
		}
	}
}

func skipApplePlistElement(dec *xml.Decoder, endName string) error {
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch v := tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			if depth > 0 {
				depth--
			}
			if depth == 0 && v.Name.Local == endName {
				return nil
			}
		}
	}
	return nil
}

func plistDictLookup(m map[string]any, key string) (any, bool) {
	if m == nil {
		return nil, false
	}
	if v, ok := m[key]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

func plistDictMap(m map[string]any, key string) map[string]any {
	v, ok := plistDictLookup(m, key)
	if !ok {
		return nil
	}
	dm, _ := v.(map[string]any)
	return dm
}

func plistDictString(m map[string]any, key string) string {
	v, ok := plistDictLookup(m, key)
	if !ok || v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return strings.TrimSpace(s)
	case []byte:
		return strings.TrimSpace(string(s))
	default:
		return ""
	}
}

func plistAsFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func plistDictSortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// resolveMacWallpaperPath turns a file:// URL or filesystem path string into an expanded local path.
func resolveMacWallpaperPath(raw, homeDir string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(s), "file://") {
		if u, err := url.Parse(s); err == nil && u.Path != "" {
			s = u.Path
		} else {
			trimmed := strings.TrimPrefix(s, "file://localhost")
			trimmed = strings.TrimPrefix(trimmed, "file://")
			if dec, dErr := url.PathUnescape(trimmed); dErr == nil {
				s = dec
			} else {
				s = trimmed
			}
		}
	}
	if homeDir != "" {
		if s == "~" {
			s = homeDir
		} else if strings.HasPrefix(s, "~/") {
			s = path.Join(homeDir, strings.TrimPrefix(s, "~/"))
		}
	}
	if !strings.HasPrefix(s, "/") {
		return ""
	}
	return path.Clean(s)
}

func decodeEmbeddedPlistBlob(raw []byte, bplistToXML func([]byte) ([]byte, error)) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	xmlBytes := raw
	if bytes.HasPrefix(raw, []byte("bplist")) {
		if bplistToXML == nil {
			return nil
		}
		converted, err := bplistToXML(raw)
		if err != nil || len(converted) == 0 {
			return nil
		}
		xmlBytes = converted
	}
	val, err := decodeAppleXMLPlist(xmlBytes)
	if err != nil {
		return nil
	}
	m, _ := val.(map[string]any)
	return m
}

func collectMacDesktopChoicesFromContainer(container map[string]any, out *[]map[string]any) {
	if container == nil {
		return
	}
	appendChoices := func(section map[string]any) {
		if section == nil {
			return
		}
		if content := plistDictMap(section, "Content"); content != nil {
			if rawChoices, ok := plistDictLookup(content, "Choices"); ok {
				if arr, ok := rawChoices.([]any); ok {
					for _, item := range arr {
						if cm, ok := item.(map[string]any); ok {
							*out = append(*out, cm)
						}
					}
				}
			}
		}
	}
	// macOS 14/15/26 stores the active wallpaper under "Linked" when Desktop and Screen Saver
	// share the same selection (Type == "linked"), and under "Desktop" otherwise.
	if strings.EqualFold(plistDictString(container, "Type"), "linked") {
		appendChoices(plistDictMap(container, "Linked"))
		appendChoices(plistDictMap(container, "Desktop"))
	} else {
		appendChoices(plistDictMap(container, "Desktop"))
		appendChoices(plistDictMap(container, "Linked"))
	}
}

// extractMacWallpaperIndexCandidates walks macOS Store/Index.plist (and nested Configuration blobs)
// and returns ordered wallpaper candidates across Displays, Spaces, AllSpacesAndDisplays, and SystemDefault.
func extractMacWallpaperIndexCandidates(
	indexXML []byte,
	homeDir string,
	bplistToXML func([]byte) ([]byte, error),
) ([]macWallpaperCandidate, error) {
	rootVal, err := decodeAppleXMLPlist(indexXML)
	if err != nil {
		return nil, err
	}
	root, ok := rootVal.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("unexpected Index.plist root type")
	}

	var choices []map[string]any
	if displays := plistDictMap(root, "Displays"); displays != nil {
		for _, k := range plistDictSortedKeys(displays) {
			if dm, ok := displays[k].(map[string]any); ok {
				collectMacDesktopChoicesFromContainer(dm, &choices)
			}
		}
	}
	if spaces := plistDictMap(root, "Spaces"); spaces != nil {
		for _, sk := range plistDictSortedKeys(spaces) {
			if sm, ok := spaces[sk].(map[string]any); ok {
				collectMacDesktopChoicesFromContainer(sm, &choices)
				if spaceDisplays := plistDictMap(sm, "Displays"); spaceDisplays != nil {
					for _, dk := range plistDictSortedKeys(spaceDisplays) {
						if dm, ok := spaceDisplays[dk].(map[string]any); ok {
							collectMacDesktopChoicesFromContainer(dm, &choices)
						}
					}
				}
				if defMap := plistDictMap(sm, "Default"); defMap != nil {
					collectMacDesktopChoicesFromContainer(defMap, &choices)
				}
			}
		}
	}
	collectMacDesktopChoicesFromContainer(plistDictMap(root, "AllSpacesAndDisplays"), &choices)
	collectMacDesktopChoicesFromContainer(plistDictMap(root, "SystemDefault"), &choices)

	var out []macWallpaperCandidate
	seen := make(map[string]struct{})
	addCand := func(c macWallpaperCandidate) {
		var key string
		switch c.Kind {
		case macWallpaperKindFile:
			if c.Path == "" {
				return
			}
			key = "f:" + c.Path
		case macWallpaperKindAerial:
			if c.AssetID == "" {
				return
			}
			key = "a:" + strings.ToUpper(c.AssetID)
		case macWallpaperKindSolid:
			key = fmt.Sprintf("s:%d,%d,%d", c.SolidRGB[0], c.SolidRGB[1], c.SolidRGB[2])
		default:
			return
		}
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		out = append(out, c)
	}

	for _, choice := range choices {
		provider := strings.ToLower(plistDictString(choice, "Provider"))

		if rawFiles, ok := plistDictLookup(choice, "Files"); ok {
			if files, ok := rawFiles.([]any); ok {
				for _, f := range files {
					if fm, ok := f.(map[string]any); ok {
						for _, k := range []string{"relative", "absolute", "path", "url"} {
							if p := resolveMacWallpaperPath(plistDictString(fm, k), homeDir); p != "" {
								addCand(macWallpaperCandidate{Kind: macWallpaperKindFile, Path: p})
							}
						}
					} else if fs, ok := f.(string); ok {
						if p := resolveMacWallpaperPath(fs, homeDir); p != "" {
							addCand(macWallpaperCandidate{Kind: macWallpaperKindFile, Path: p})
						}
					}
				}
			}
		}

		if cfgRaw, ok := plistDictLookup(choice, "Configuration"); ok {
			if blob, ok := cfgRaw.([]byte); ok && len(blob) > 0 {
				if cfgMap := decodeEmbeddedPlistBlob(blob, bplistToXML); cfgMap != nil {
					if assetID := plistDictString(cfgMap, "assetID"); assetID != "" {
						addCand(macWallpaperCandidate{Kind: macWallpaperKindAerial, AssetID: assetID})
					}
					extractURLMapPaths(cfgMap, homeDir, func(p string) {
						addCand(macWallpaperCandidate{Kind: macWallpaperKindFile, Path: p})
					})
					if rgb, ok := extractMacColorFromConfig(cfgMap); ok {
						addCand(macWallpaperCandidate{Kind: macWallpaperKindSolid, SolidRGB: rgb})
					} else if strings.Contains(provider, "color") {
						if rgb, ok := extractMacColorFromConfig(choice); ok {
							addCand(macWallpaperCandidate{Kind: macWallpaperKindSolid, SolidRGB: rgb})
						}
					}
				}
			}
		}

		if strings.Contains(provider, "default") {
			// Skip bare "default" idle choices; fallbacks handle unconfigured Desktop choices.
			continue
		}
	}

	return out, nil
}

func extractURLMapPaths(m map[string]any, homeDir string, add func(string)) {
	if m == nil {
		return
	}
	for _, key := range []string{"url", "imageFileURL", "imagePath", "filePath", "relative", "absolute"} {
		v, ok := plistDictLookup(m, key)
		if !ok || v == nil {
			continue
		}
		switch tv := v.(type) {
		case string:
			if p := resolveMacWallpaperPath(tv, homeDir); p != "" {
				add(p)
			}
		case map[string]any:
			for _, subKey := range []string{"relative", "absolute", "path", "url"} {
				if p := resolveMacWallpaperPath(plistDictString(tv, subKey), homeDir); p != "" {
					add(p)
				}
			}
		}
	}
}

func extractMacColorFromConfig(m map[string]any) ([3]uint8, bool) {
	if m == nil {
		return [3]uint8{}, false
	}
	target := m
	if cm := plistDictMap(m, "color"); cm != nil {
		target = cm
	}
	rRaw, rOk := plistDictLookup(target, "red")
	gRaw, gOk := plistDictLookup(target, "green")
	bRaw, bOk := plistDictLookup(target, "blue")
	if !rOk || !gOk || !bOk {
		return [3]uint8{}, false
	}
	rf, rNum := plistAsFloat64(rRaw)
	gf, gNum := plistAsFloat64(gRaw)
	bf, bNum := plistAsFloat64(bRaw)
	if !rNum || !gNum || !bNum {
		return [3]uint8{}, false
	}
	toByte := func(v float64) uint8 {
		if v <= 1.0 && v >= 0.0 {
			return uint8(math.Round(v * 255.0))
		}
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(math.Round(v))
	}
	return [3]uint8{toByte(rf), toByte(gf), toByte(bf)}, true
}

// extractMacDesktopFilePaths extracts wallpaper image paths from a `.madesktop` XML plist.
func extractMacDesktopFilePaths(plistXML []byte, homeDir string) []string {
	val, err := decodeAppleXMLPlist(plistXML)
	if err != nil {
		return nil
	}
	m, ok := val.(map[string]any)
	if !ok {
		return nil
	}
	var out []string
	seen := make(map[string]struct{})
	addPath := func(raw string) {
		p := resolveMacWallpaperPath(raw, homeDir)
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	for _, k := range []string{"desktopPicturePath", "thumbnailPath", "imagePath", "filePath"} {
		addPath(plistDictString(m, k))
	}
	return out
}

// extractLegacyMacDesktopPaths reads ~/Library/Preferences/com.apple.desktop.plist XML for older macOS setups.
func extractLegacyMacDesktopPaths(plistXML []byte, homeDir string) []string {
	val, err := decodeAppleXMLPlist(plistXML)
	if err != nil {
		return nil
	}
	root, ok := val.(map[string]any)
	if !ok {
		return nil
	}
	bg := plistDictMap(root, "Background")
	if bg == nil {
		return nil
	}

	var out []string
	seen := make(map[string]struct{})
	addPath := func(raw string) {
		p := resolveMacWallpaperPath(raw, homeDir)
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}

	collectSection := func(sec map[string]any) {
		if sec == nil {
			return
		}
		for _, k := range []string{"NewImageFilePath", "ImageFilePath"} {
			addPath(plistDictString(sec, k))
		}
		if last := plistDictString(sec, "LastName"); last != "" && !strings.HasPrefix(last, "/") {
			if dir := resolveMacWallpaperPath(plistDictString(sec, "ChangePath"), homeDir); dir != "" {
				addPath(path.Join(dir, last))
			}
		}
	}

	if spaces := plistDictMap(bg, "spaces"); spaces != nil {
		for _, sk := range plistDictSortedKeys(spaces) {
			if sm, ok := spaces[sk].(map[string]any); ok {
				collectSection(sm)
				if def := plistDictMap(sm, "default"); def != nil {
					collectSection(def)
				}
			}
		}
	}
	collectSection(plistDictMap(bg, "default"))
	return out
}
