package tunnel

import (
	"encoding/base64"
	"testing"
)

func TestExtractMacWallpaperIndexCandidatesAerialAndFilesAndSolid(t *testing.T) {
	aerialCfg := base64.StdEncoding.EncodeToString([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>assetID</key><string>A63179A7-BC32-4307-89F0-112694889A03</string>
</dict></plist>`))

	imageCfg := base64.StdEncoding.EncodeToString([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>url</key><dict><key>relative</key><string>file:///Users/alice/Pictures/My%20Wallpaper.heic</string></dict>
</dict></plist>`))

	colorCfg := base64.StdEncoding.EncodeToString([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>color</key><dict>
    <key>red</key><real>0.2</real>
    <key>green</key><real>0.4</real>
    <key>blue</key><real>0.8</real>
  </dict>
</dict></plist>`))

	indexXML := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Displays</key>
  <dict>
    <key>DISP-1</key>
    <dict>
      <key>Desktop</key>
      <dict>
        <key>Content</key>
        <dict>
          <key>Choices</key>
          <array>
            <dict>
              <key>Configuration</key><data>` + imageCfg + `</data>
              <key>Files</key><array><dict><key>relative</key><string>file:///Users/alice/Pictures/Alt%20Photo.jpg</string></dict></array>
              <key>Provider</key><string>com.apple.wallpaper.choice.image</string>
            </dict>
          </array>
        </dict>
      </dict>
    </dict>
  </dict>
  <key>AllSpacesAndDisplays</key>
  <dict>
    <key>Desktop</key>
    <dict>
      <key>Content</key>
      <dict>
        <key>Choices</key>
        <array>
          <dict>
            <key>Configuration</key><data>` + aerialCfg + `</data>
            <key>Files</key><array/>
            <key>Provider</key><string>com.apple.wallpaper.choice.aerials</string>
          </dict>
        </array>
      </dict>
    </dict>
  </dict>
  <key>SystemDefault</key>
  <dict>
    <key>Desktop</key>
    <dict>
      <key>Content</key>
      <dict>
        <key>Choices</key>
        <array>
          <dict>
            <key>Configuration</key><data>` + colorCfg + `</data>
            <key>Files</key><array/>
            <key>Provider</key><string>com.apple.wallpaper.choice.color</string>
          </dict>
        </array>
      </dict>
    </dict>
  </dict>
</dict>
</plist>`

	cands, err := extractMacWallpaperIndexCandidates([]byte(indexXML), "/Users/alice", nil)
	if err != nil {
		t.Fatalf("extractMacWallpaperIndexCandidates: %v", err)
	}
	if len(cands) != 4 {
		t.Fatalf("expected 4 candidates, got %d: %+v", len(cands), cands)
	}
	if cands[0].Kind != macWallpaperKindFile || cands[0].Path != "/Users/alice/Pictures/Alt Photo.jpg" {
		t.Fatalf("unexpected cand[0]: %+v", cands[0])
	}
	if cands[1].Kind != macWallpaperKindFile || cands[1].Path != "/Users/alice/Pictures/My Wallpaper.heic" {
		t.Fatalf("unexpected cand[1]: %+v", cands[1])
	}
	if cands[2].Kind != macWallpaperKindAerial || cands[2].AssetID != "A63179A7-BC32-4307-89F0-112694889A03" {
		t.Fatalf("unexpected cand[2]: %+v", cands[2])
	}
	if cands[3].Kind != macWallpaperKindSolid || cands[3].SolidRGB != [3]uint8{51, 102, 204} {
		t.Fatalf("unexpected cand[3]: %+v", cands[3])
	}
}

func TestExtractMacDesktopFilePathsAndLegacyPlist(t *testing.T) {
	madesktopXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
  <key>mobileAssetID</key><string>Big Sur Aerial</string>
  <key>thumbnailPath</key><string>/System/Library/Desktop Pictures/.thumbnails/Big Sur Aerial.heic</string>
</dict>
</plist>`
	paths := extractMacDesktopFilePaths([]byte(madesktopXML), "/Users/alice")
	if len(paths) != 1 || paths[0] != "/System/Library/Desktop Pictures/.thumbnails/Big Sur Aerial.heic" {
		t.Fatalf("unexpected .madesktop paths: %+v", paths)
	}

	legacyXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
  <key>Background</key>
  <dict>
    <key>default</key>
    <dict>
      <key>ImageFilePath</key><string>~/Pictures/Custom.png</string>
    </dict>
  </dict>
</dict>
</plist>`
	legacyPaths := extractLegacyMacDesktopPaths([]byte(legacyXML), "/Users/alice")
	if len(legacyPaths) != 1 || legacyPaths[0] != "/Users/alice/Pictures/Custom.png" {
		t.Fatalf("unexpected legacy paths: %+v", legacyPaths)
	}
}

func TestExtractMacWallpaperIndexCandidatesLinkedContainer(t *testing.T) {
	aerialCfg := base64.StdEncoding.EncodeToString([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>assetID</key><string>4C108785-A7BA-422E-9C79-B0129F1D5550</string>
</dict></plist>`))

	indexXML := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>AllSpacesAndDisplays</key>
  <dict>
    <key>Type</key><string>linked</string>
    <key>Linked</key>
    <dict>
      <key>Content</key>
      <dict>
        <key>Choices</key>
        <array>
          <dict>
            <key>Configuration</key><data>` + aerialCfg + `</data>
            <key>Files</key><array/>
            <key>Provider</key><string>com.apple.wallpaper.choice.aerials</string>
          </dict>
        </array>
      </dict>
    </dict>
  </dict>
</dict>
</plist>`

	cands, err := extractMacWallpaperIndexCandidates([]byte(indexXML), "/Users/alice", nil)
	if err != nil {
		t.Fatalf("extractMacWallpaperIndexCandidates(linked): %v", err)
	}
	if len(cands) != 1 {
		t.Fatalf("expected 1 candidate from Linked container, got %d: %+v", len(cands), cands)
	}
	if cands[0].Kind != macWallpaperKindAerial || cands[0].AssetID != "4C108785-A7BA-422E-9C79-B0129F1D5550" {
		t.Fatalf("unexpected linked candidate: %+v", cands[0])
	}
}
