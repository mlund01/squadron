package config

import (
	"os"
	"path/filepath"
	"squadron/config/runtimevars"
	"testing"
)

func TestVariableDeclarationsIgnorePacketContents(t *testing.T) {
	dir := t.TempDir()
	packet := filepath.Join(dir, "data")
	if err := os.MkdirAll(packet, 0700); err != nil {
		t.Fatal(err)
	}
	root := `variable "packet_dir" { secret = false }
variable "workspace_region" { secret = false }
packet "reference" { path = vars.packet_dir }
`
	if err := os.WriteFile(filepath.Join(dir, "main.hcl"), []byte(root), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packet, "broken.hcl"), []byte(`not valid {`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packet, "inner.hcl"), []byte(`variable "packet_public" { secret = false }
variable "packet_secret" { secret = true }
`), 0600); err != nil {
		t.Fatal(err)
	}
	values := map[string]runtimevars.Value{"packet_dir": {Value: "data", Secret: false}}
	declarations, err := LoadVariableDeclarations(dir, values)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	for _, variable := range declarations {
		seen[variable.Name] = true
	}
	if !seen["packet_dir"] || !seen["workspace_region"] || seen["packet_public"] || !seen["packet_secret"] {
		t.Fatalf("unexpected declarations: %v", seen)
	}
}

func TestVariableDeclarationsRejectPacketBoundaryControlledInsidePacket(t *testing.T) {
	dir := t.TempDir()
	packet := filepath.Join(dir, "data")
	if err := os.MkdirAll(packet, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.hcl"), []byte(`packet "reference" { path = vars.packet_dir }`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packet, "inner.hcl"), []byte(`variable "packet_dir" { default = "data" }`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadVariableDeclarations(dir, nil); err == nil {
		t.Fatal("packet content controlled its own boundary")
	}
}
