package driver

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestLoadDriverSettingsIgnoresKeysRemovedFromSchema(t *testing.T) {
	configDir := t.TempDir()
	wantStored := map[string]any{"renamed": "old", "retained": "saved", "noDefault": "kept", "removed": true}
	if err := SaveDriverSettings(configDir, "sample-driver", wantStored); err != nil {
		t.Fatal(err)
	}

	schema := []SettingField{
		{Key: "retained", Type: "string", Default: "default"},
		{Key: "renamed", Type: "string", Default: "new-default"},
		{Key: "noDefault", Type: "string"},
		{Key: "added", Type: "boolean", Default: true},
	}
	got, err := LoadDriverSettings(configDir, "sample-driver", schema)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"retained": "saved", "renamed": "old", "noDefault": "kept", "added": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("settings = %#v, want %#v", got, want)
	}

	settingsPath, err := DriverSettingsPath(configDir, "sample-driver")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var persisted map[string]any
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if len(persisted) != len(wantStored) || persisted["removed"] != true {
		t.Fatalf("loading settings should not rewrite stored data: %#v", persisted)
	}
}

func TestLoadDriverSettingsWithoutSchemaPreservesStoredKeys(t *testing.T) {
	configDir := t.TempDir()
	want := map[string]any{"legacy": "value", "renamed": float64(4)}
	if err := SaveDriverSettings(configDir, "sample-driver", want); err != nil {
		t.Fatal(err)
	}

	got, err := LoadDriverSettings(configDir, "sample-driver", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("settings = %#v, want %#v", got, want)
	}
}

func TestLoadDriverSettingsWithEmptySchemaIgnoresStoredKeys(t *testing.T) {
	configDir := t.TempDir()
	if err := SaveDriverSettings(configDir, "sample-driver", map[string]any{"legacy": "value"}); err != nil {
		t.Fatal(err)
	}

	got, err := LoadDriverSettings(configDir, "sample-driver", []SettingField{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("settings = %#v, want empty settings", got)
	}
}
