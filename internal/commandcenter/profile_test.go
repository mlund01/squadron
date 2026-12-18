package commandcenter

import (
	"encoding/base64"
	"errors"
	"github.com/mlund01/squadron-wire/workeridentity"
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
	profile.URL = "wss://command.example.com/ws"
	if err := profile.Validate(); err != nil {
		t.Fatalf("secure profile rejected: %v", err)
	}
}
