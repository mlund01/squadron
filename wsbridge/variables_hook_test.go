package wsbridge

import (
	"errors"
	"github.com/mlund01/squadron-wire/v2/protocol"
	"os"
	"path/filepath"
	"squadron/config"
	"squadron/config/runtimevars"
	"testing"
)

func TestVariableSyncInitializesDependencyBeforeConfigReload(t *testing.T) {
	runtimevars.Replace(nil)
	t.Cleanup(func() { runtimevars.Replace(nil) })
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "variables.hcl"), []byte(`variable "host_key" { secret = true }`), 0600); err != nil {
		t.Fatal(err)
	}
	client := NewClient(&config.Config{}, false, "not ready", dir, nil, "test")
	called := false
	client.OnVariablesSynced = func() error {
		called = true
		value, err := runtimevars.Get("host_key")
		if err != nil || value != "synced-key" {
			return errors.New("snapshot was not installed")
		}
		if client.HasConfig() {
			return errors.New("reload occurred too early")
		}
		return nil
	}
	env, err := protocol.NewEvent("sync_variables", map[string]any{"values": map[string]any{"host_key": map[string]any{"value": "synced-key", "secret": true}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.handleSyncVariables(env); err != nil {
		t.Fatal(err)
	}
	if !called || !client.HasConfig() {
		t.Fatal("sync hook or reload did not complete")
	}
}

func TestVariableSyncDependencyFailureKeepsConfigUnavailable(t *testing.T) {
	runtimevars.Replace(nil)
	t.Cleanup(func() { runtimevars.Replace(nil) })
	client := NewClient(&config.Config{}, false, "not ready", t.TempDir(), nil, "test")
	client.OnVariablesSynced = func() error { return errors.New("dependency unavailable") }
	env, err := protocol.NewEvent("sync_variables", map[string]any{"values": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.handleSyncVariables(env); err != nil {
		t.Fatal(err)
	}
	if client.HasConfig() {
		t.Fatal("failed dependency was treated as ready")
	}
}

func TestVariableSyncProtectsUndeclaredValuesBeforeReload(t *testing.T) {
	runtimevars.Replace(nil)
	t.Cleanup(func() { runtimevars.Replace(nil) })
	client := NewClient(&config.Config{}, false, "not ready", t.TempDir(), nil, "test")
	called := false
	client.OnVariablesSynced = func() error {
		called = true
		if !runtimevars.ContainsProtected("undeclared-sync-value") {
			return errors.New("undeclared value was visible before reload")
		}
		return nil
	}
	env, err := protocol.NewEvent("sync_variables", map[string]any{"values": map[string]any{"new_unknown": map[string]any{"value": "undeclared-sync-value", "secret": false}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.handleSyncVariables(env); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("variable hook was not invoked")
	}
}

func TestVariableSyncPreservesDeclaredPublicValuesBeforeReload(t *testing.T) {
	runtimevars.Replace(nil)
	t.Cleanup(func() { runtimevars.Replace(nil) })
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "variables.hcl"), []byte(`variable "region_for_sync" { secret = false }`), 0600); err != nil {
		t.Fatal(err)
	}
	client := NewClient(&config.Config{}, false, "not ready", dir, nil, "test")
	called := false
	client.OnVariablesSynced = func() error {
		called = true
		if runtimevars.ContainsProtected("xqj-nkr-28573") {
			return errors.New("public variable was incorrectly protected")
		}
		return nil
	}
	env, err := protocol.NewEvent("sync_variables", map[string]any{"values": map[string]any{"region_for_sync": map[string]any{"value": "xqj-nkr-28573", "secret": false}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.handleSyncVariables(env); err != nil {
		t.Fatal(err)
	}
	if !called || !client.HasConfig() {
		t.Fatal("declared public variable did not synchronize successfully")
	}
}

func TestVariableSyncKeepsPreviousSnapshotWhenDeclarationsAreInvalid(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"existing": {Value: "previous-value", Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "broken.hcl"), []byte(`variable "missing" {`), 0600); err != nil {
		t.Fatal(err)
	}
	client := NewClient(&config.Config{}, true, "", dir, nil, "test")
	env, err := protocol.NewEvent("sync_variables", map[string]any{"values": map[string]any{"new": map[string]any{"value": "should-not-install", "secret": false}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.handleSyncVariables(env); err != nil {
		t.Fatal(err)
	}
	value, err := runtimevars.Get("existing")
	if err != nil || value != "previous-value" || client.HasConfig() {
		t.Fatal("invalid declarations replaced the previous snapshot or reported ready")
	}
}

func TestVariableSyncReadsDeclarationsInNestedDirectories(t *testing.T) {
	runtimevars.Replace(nil)
	t.Cleanup(func() { runtimevars.Replace(nil) })
	dir := t.TempDir()
	nested := filepath.Join(dir, "settings")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "variables.hcl"), []byte(`variable "nested_region" { secret = false }`), 0600); err != nil {
		t.Fatal(err)
	}
	client := NewClient(&config.Config{}, false, "not ready", dir, nil, "test")
	client.OnVariablesSynced = func() error {
		if runtimevars.ContainsProtected("pzd-wlk-78492") {
			return errors.New("nested public variable was incorrectly protected")
		}
		return nil
	}
	env, err := protocol.NewEvent("sync_variables", map[string]any{"values": map[string]any{"nested_region": map[string]any{"value": "pzd-wlk-78492", "secret": false}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.handleSyncVariables(env); err != nil {
		t.Fatal(err)
	}
	if !client.HasConfig() {
		t.Fatal("nested declaration did not synchronize")
	}
}

func TestPreparedConfigFailurePreservesCurrentConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.hcl"), []byte(`variable "newvar" { default = "new" }`), 0600); err != nil {
		t.Fatal(err)
	}
	old := &config.Config{Variables: []config.Variable{{Name: "oldvar"}}}
	client := NewClient(old, true, "", dir, nil, "test")
	client.OnConfigPrepared = func(newCfg *config.Config) error {
		if len(newCfg.Variables) != 1 || newCfg.Variables[0].Name != "newvar" {
			t.Fatal("callback did not receive new configuration")
		}
		return errors.New("gateway failed")
	}
	if err := client.ReloadConfig(); err == nil {
		t.Fatal("preparation failure was ignored")
	}
	if client.GetConfig() != old {
		t.Fatal("failed preparation replaced current configuration")
	}
}
