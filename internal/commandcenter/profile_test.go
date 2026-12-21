package commandcenter

import (
	"encoding/base64"
	"errors"
	"github.com/mlund01/squadron-wire/v2/workeridentity"
	"os"
	"testing"
)

func TestSaveAndLoad(t *testing.T) {
	home := t.TempDir()
	key, err := workeridentity.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	private, err := workeridentity.MarshalPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	want := Profile{
		URL:        "wss://command.example.com/ws",
		WorkerID:   "worker-1",
		PrivateKey: base64.RawStdEncoding.EncodeToString(private),
	}
	if err := Save(home, want); err != nil {
		t.Fatalf("save profile: %v", err)
	}

	got, err := Load(home)
	if err != nil {
		t.Fatalf("load profile: %v", err)
	}
	if got != want {
		t.Fatalf("profile = %#v, want %#v", got, want)
	}

	info, err := os.Stat(ProfilePath(home))
	if err != nil {
		t.Fatalf("stat profile: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("profile permissions = %o, want 0600", info.Mode().Perm())
	}
}

func TestLoadReturnsNotConfigured(t *testing.T) {
	_, err := Load(t.TempDir())
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("load error = %v, want ErrNotConfigured", err)
	}
}

func TestProfileRequiresSecureWorkerURL(t *testing.T) {
	key, err := workeridentity.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	private, err := workeridentity.MarshalPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	profile := Profile{URL: "ws://localhost:8081/ws", WorkerID: "worker-1", PrivateKey: base64.RawStdEncoding.EncodeToString(private)}
	if err := profile.Validate(); err == nil {
		t.Fatal("plaintext worker URL accepted")
	}
	profile.InsecureLocal = true
	if err := profile.Validate(); err != nil {
		t.Fatalf("explicit local override rejected: %v", err)
	}
	profile.URL = "ws://command.example.com/ws"
	if err := profile.Validate(); err == nil {
		t.Fatal("accepted remote plaintext worker URL")
	}
	profile.InsecureLocal = false
	profile.URL = "wss://command.example.com/ws"
	if err := profile.Validate(); err != nil {
		t.Fatalf("secure profile rejected: %v", err)
	}
}

func TestLocalHTTPBaseRequiresExplicitLoopbackOverride(t *testing.T) {
	if _, err := HTTPBase("ws://localhost:8080/ws", false); err == nil {
		t.Fatal("accepted plaintext without override")
	}
	if got, err := HTTPBase("ws://localhost:8080/ws", true); err != nil || got != "http://localhost:8080" {
		t.Fatalf("local base = %q, %v", got, err)
	}
	if _, err := HTTPBase("ws://remote.example/ws", true); err == nil {
		t.Fatal("accepted remote plaintext")
	}
	code, err := NewWorkerPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil || len(decoded) != 32 {
		t.Fatalf("pairing code has insufficient entropy: %v", err)
	}
}
