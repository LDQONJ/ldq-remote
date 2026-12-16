//go:build windows

package main

import (
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const dwriteFactoryTypeShared = 0

var (
	dwriteDLL                = windows.NewLazySystemDLL("dwrite.dll")
	procDWriteCreateFactory  = dwriteDLL.NewProc("DWriteCreateFactory")
	gdiFontDLL               = windows.NewLazySystemDLL("gdi32.dll")
	procEnumFontFamiliesExW  = gdiFontDLL.NewProc("EnumFontFamiliesExW")
	userFontDLL              = windows.NewLazySystemDLL("user32.dll")
	procFontGetDC            = userFontDLL.NewProc("GetDC")
	procFontReleaseDC        = userFontDLL.NewProc("ReleaseDC")
	iidIDWriteFactory        = windows.GUID{
		Data1: 0xb859ee5a,
		Data2: 0xd838,
		Data3: 0x4b5b,
		Data4: [8]byte{0xa2, 0xe8, 0x1a, 0xdc, 0x7d, 0x93, 0xdb, 0x48},
	}
)

type comObject struct {
	vtbl *[16]uintptr
}

func comRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	vtbl := (*comObject)(unsafe.Pointer(obj)).vtbl
	_, _, _ = syscall.SyscallN(vtbl[2], obj)
}

func readLocalizedStringAt(namesPtr uintptr, idx uint32) string {
	vtbl := (*comObject)(unsafe.Pointer(namesPtr)).vtbl
	var length uint32
	hr, _, _ := syscall.SyscallN(vtbl[7], namesPtr, uintptr(idx), uintptr(unsafe.Pointer(&length))) // GetStringLength
	if int32(hr) < 0 || length == 0 || length > 512 {
		return ""
	}
	buf := make([]uint16, length+1)
	hr, _, _ = syscall.SyscallN(vtbl[8], namesPtr, uintptr(idx), uintptr(unsafe.Pointer(&buf[0])), uintptr(length+1)) // GetString
	if int32(hr) < 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

func findLocalizedStringByLocale(namesPtr uintptr, locale string) (string, bool) {
	vtbl := (*comObject)(unsafe.Pointer(namesPtr)).vtbl
	localePtr, err := windows.UTF16PtrFromString(locale)
	if err != nil {
		return "", false
	}
	var idx uint32
	var exists uint32
	hr, _, _ := syscall.SyscallN( // FindLocaleName
		vtbl[4],
		namesPtr,
		uintptr(unsafe.Pointer(localePtr)),
		uintptr(unsafe.Pointer(&idx)),
		uintptr(unsafe.Pointer(&exists)),
	)
	if int32(hr) < 0 || exists == 0 {
		return "", false
	}
	s := readLocalizedStringAt(namesPtr, idx)
	return s, s != ""
}

func readLocalizedLocaleAt(namesPtr uintptr, idx uint32) string {
	vtbl := (*comObject)(unsafe.Pointer(namesPtr)).vtbl
	var length uint32
	hr, _, _ := syscall.SyscallN(vtbl[5], namesPtr, uintptr(idx), uintptr(unsafe.Pointer(&length))) // GetLocaleNameLength
	if int32(hr) < 0 || length == 0 || length > 64 {
		return ""
	}
	buf := make([]uint16, length+1)
	hr, _, _ = syscall.SyscallN(vtbl[6], namesPtr, uintptr(idx), uintptr(unsafe.Pointer(&buf[0])), uintptr(length+1)) // GetLocaleName
	if int32(hr) < 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

func listInstalledSystemFontsDirectWrite() ([]SystemFontOption, bool) {
	if err := dwriteDLL.Load(); err != nil {
		return nil, false
	}
	var factory uintptr
	hr, _, _ := procDWriteCreateFactory.Call(
		dwriteFactoryTypeShared,
		uintptr(unsafe.Pointer(&iidIDWriteFactory)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if int32(hr) < 0 || factory == 0 {
		return nil, false
	}
	defer comRelease(factory)

	factoryVtbl := (*comObject)(unsafe.Pointer(factory)).vtbl
	var collection uintptr
	hr, _, _ = syscall.SyscallN(factoryVtbl[3], factory, uintptr(unsafe.Pointer(&collection)), 0) // GetSystemFontCollection
	if int32(hr) < 0 || collection == 0 {
		return nil, false
	}
	defer comRelease(collection)

	collVtbl := (*comObject)(unsafe.Pointer(collection)).vtbl
	countRet, _, _ := syscall.SyscallN(collVtbl[3], collection) // GetFontFamilyCount
	count := uint32(countRet)
	if count == 0 {
		return nil, false
	}

	out := make([]SystemFontOption, 0, int(count))
	for i := uint32(0); i < count; i++ {
		var family uintptr
		hr, _, _ = syscall.SyscallN(collVtbl[4], collection, uintptr(i), uintptr(unsafe.Pointer(&family))) // GetFontFamily
		if int32(hr) < 0 || family == 0 {
			continue
		}
		var names uintptr
		famVtbl := (*comObject)(unsafe.Pointer(family)).vtbl
		hr, _, _ = syscall.SyscallN(famVtbl[6], family, uintptr(unsafe.Pointer(&names))) // GetFamilyNames
		comRelease(family)
		if int32(hr) < 0 || names == 0 {
			continue
		}

		namesVtbl := (*comObject)(unsafe.Pointer(names)).vtbl
		nameCountRet, _, _ := syscall.SyscallN(namesVtbl[3], names) // GetCount
		nameCount := uint32(nameCountRet)
		if nameCount > 0 {
			canonical, okEn := findLocalizedStringByLocale(names, "en-us")
			if !okEn {
				canonical = readLocalizedStringAt(names, 0)
			}
			display := ""
			hasZh := false
			for _, loc := range []string{"zh-cn", "zh-hans", "zh-sg", "zh-tw", "zh-hk", "zh-hant"} {
				if s, ok := findLocalizedStringByLocale(names, loc); ok {
					hasZh = true
					if display == "" {
						display = s
					}
				}
			}
			if !hasZh {
				for ni := uint32(0); ni < nameCount; ni++ {
					loc := readLocalizedLocaleAt(names, ni)
					if len(loc) >= 2 && (loc[0] == 'z' || loc[0] == 'Z') && (loc[1] == 'h' || loc[1] == 'H') {
						hasZh = true
						if display == "" {
							display = readLocalizedStringAt(names, ni)
						}
						break
					}
				}
			}
			if display == "" {
				display = canonical
			}
			if canonical != "" {
				out = append(out, SystemFontOption{
					Family:      canonical,
					DisplayName: display,
					CJK:         hasZh,
				})
			}
		}
		comRelease(names)
	}
	return normalizeAndSortSystemFontOptions(out), true
}

type winLogFontW struct {
	LfHeight         int32
	LfWidth          int32
	LfEscapement     int32
	LfOrientation    int32
	LfWeight         int32
	LfItalic         byte
	LfUnderline      byte
	LfStrikeOut      byte
	LfCharSet        byte
	LfOutPrecision   byte
	LfClipPrecision  byte
	LfQuality        byte
	LfPitchAndFamily byte
	LfFaceName       [32]uint16
}

func listInstalledSystemFontsGDI() []SystemFontOption {
	hdc, _, _ := procFontGetDC.Call(0)
	if hdc == 0 {
		return nil
	}
	defer procFontReleaseDC.Call(0, hdc)

	var lf winLogFontW
	lf.LfCharSet = 1 // DEFAULT_CHARSET
	collected := make([]SystemFontOption, 0, 128)
	cb := syscall.NewCallback(func(lpelfe, lpntme, fontType, lParam uintptr) uintptr {
		const rasterFontType = 0x0001
		if fontType == rasterFontType || lpelfe == 0 {
			return 1
		}
		f := (*winLogFontW)(unsafe.Pointer(lpelfe))
		face := utf16.Decode(f.LfFaceName[:])
		for idx, r := range face {
			if r == 0 {
				face = face[:idx]
				break
			}
		}
		name := string(face)
		if name != "" {
			collected = append(collected, SystemFontOption{
				Family:      name,
				DisplayName: name,
			})
		}
		return 1
	})
	_, _, _ = procEnumFontFamiliesExW.Call(hdc, uintptr(unsafe.Pointer(&lf)), cb, 0, 0)
	return normalizeAndSortSystemFontOptions(collected)
}

func listInstalledSystemFonts() []SystemFontOption {
	if fonts, ok := listInstalledSystemFontsDirectWrite(); ok && len(fonts) > 0 {
		return fonts
	}
	return listInstalledSystemFontsGDI()
}
