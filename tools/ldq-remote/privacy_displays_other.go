//go:build !windows && !(darwin && cgo)

package main

func platformListPhysicalDisplays() []PrivacyPhysicalDisplay {
	return []PrivacyPhysicalDisplay{}
}

func platformNotifyPrivacySettingsChanged() {}
