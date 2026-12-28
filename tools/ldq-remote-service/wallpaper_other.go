//go:build !windows && !darwin && (!linux || android)

package tunnel

import "errors"

type wallpaperCandidateSource struct {
	path string
	size int64
	mod  int64
}

func readActiveWallpaperSnapshot(prevSource wallpaperCandidateSource, prevSnap WallpaperSnapshot) (WallpaperSnapshot, wallpaperCandidateSource, error) {
	if len(prevSnap.JPEG) > 0 && prevSnap.Hash != "" {
		return prevSnap, prevSource, nil
	}
	return WallpaperSnapshot{}, wallpaperCandidateSource{}, errors.New("desktop wallpaper capture requires Windows")
}
