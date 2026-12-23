package main

import (
	"path/filepath"
	"testing"
)

func TestSaveRemoteProfilePreservesRequireAuthFlag(t *testing.T) {
	dir := t.TempDir()
	app := NewApp()
	app.stateDirOverride = dir

	base := RemoteHostProfile{
		ID:                       "dev-auth-1",
		Name:                     "Auth Test PC",
		Host:                     "192.168.1.10",
		Port:                     3389,
		SessionProtocol:          SessionProtocolRDP,
		TransportMode:            TransportDirectTCP,
		RequireAuthBeforeConnect: true,
	}
	if _, err := app.SaveRemoteProfile(base); err != nil {
		t.Fatalf("SaveRemoteProfile(create): %v", err)
	}
	loaded, err := loadRemoteProfilesFromPath(filepath.Join(dir, clientProfilesFileName))
	if err != nil || len(loaded) != 1 {
		t.Fatalf("loadRemoteProfilesFromPath: len=%d err=%v", len(loaded), err)
	}
	if loaded[0].RequireAuthBeforeConnect {
		t.Fatal("expected SaveRemoteProfile to force requireAuthBeforeConnect=false on create")
	}

	// Simulate an already-authorized toggle written to disk.
	loaded[0].RequireAuthBeforeConnect = true
	if err := saveRemoteProfilesAtomic(filepath.Join(dir, clientProfilesFileName), loaded); err != nil {
		t.Fatalf("saveRemoteProfilesAtomic: %v", err)
	}

	updated := loaded[0]
	updated.RequireAuthBeforeConnect = false
	updated.Name = "Auth Test PC Renamed"
	if _, err := app.SaveRemoteProfile(updated); err != nil {
		t.Fatalf("SaveRemoteProfile(update): %v", err)
	}
	after, err := loadRemoteProfilesFromPath(filepath.Join(dir, clientProfilesFileName))
	if err != nil || len(after) != 1 {
		t.Fatalf("loadRemoteProfilesFromPath(after): len=%d err=%v", len(after), err)
	}
	if !after[0].RequireAuthBeforeConnect {
		t.Fatal("expected SaveRemoteProfile to preserve existing requireAuthBeforeConnect=true")
	}
	if after[0].Name != "Auth Test PC Renamed" {
		t.Fatalf("expected name update to apply, got %q", after[0].Name)
	}
}
