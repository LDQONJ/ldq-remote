//go:build !windows && !linux && !(darwin && cgo)

package main

func platformListPhysicalDisplays() []PrivacyPhysicalDisplay {
	return []PrivacyPhysicalDisplay{}
}

func platformNotifyPrivacySettingsChanged() {}
