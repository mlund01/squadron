package cmd

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCurrentReleaseChannel(t *testing.T) {
	for _, test := range []struct {
		tag     string
		allowed bool
	}{
		{"v1.0.0", true}, {"v1.9.2", true}, {"v0.0.90", false},
		{"v0.9.0", false}, {"v2.0.0", false}, {"v1.0.0-rc.1", false},
		{"v1.0.0+build", false}, {"v1.0", false}, {"v1.00.0", false},
	} {
		if got := currentReleaseTag(test.tag); got != test.allowed {
			t.Errorf("tag %q allowed=%t, want %t", test.tag, got, test.allowed)
		}
	}
}

func TestCurrentInstallerKeepsLegacyInstallation(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("installer fixture uses tar")
	}
	if _, pyErr := exec.LookPath("python3"); pyErr != nil {
		if _, jqErr := exec.LookPath("jq"); jqErr != nil {
			t.Skip("installer discovery requires Python or jq")
		}
	}
	dir := t.TempDir()
	legacy := filepath.Join(dir, ".local", "bin", "squadron")
	if err := os.MkdirAll(filepath.Dir(legacy), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("legacy"), 0755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "archive.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	data := []byte("current binary")
	if err := tw.WriteHeader(&tar.Header{Name: "squadron", Mode: 0755, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	checksums := filepath.Join(dir, "checksums")
	name := fmt.Sprintf("squadron_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	if err := os.WriteFile(checksums, []byte(fmt.Sprintf("%x  %s\n", sum, name)), 0600); err != nil {
		t.Fatal(err)
	}
	mock := `#!/bin/sh
printf '%s\n' "$*" >> "$REQUEST_LOG"
case "$2" in
  *releases\?*) printf '%s\n' '[{"tag_name":"v0.0.90","draft":false,"prerelease":false},{"tag_name":"v1.2.0","draft":false,"prerelease":false},{"tag_name":"v1.9.0","draft":false,"prerelease":true},{"tag_name":"v2.0.0","draft":false,"prerelease":false}]' ;;
  */checksums.txt) cp "$TEST_CHECKSUMS" "$4" ;;
  *.tar.gz) cp "$TEST_ARCHIVE" "$4" ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte(mock), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "../install-current.sh")
	cmd.Env = append(os.Environ(), "HOME="+dir, "INSTALL_DIR=", "PATH="+dir+":"+os.Getenv("PATH"), "REQUEST_LOG="+filepath.Join(dir, "requests"), "TEST_CHECKSUMS="+checksums, "TEST_ARCHIVE="+archive)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install failed: %v\n%s", err, output)
	}
	installed, err := os.ReadFile(filepath.Join(dir, ".local", "share", "squadron", "bin", "squadron"))
	if err != nil || string(installed) != string(data) {
		t.Fatalf("current installation: %q %v", installed, err)
	}
	old, err := os.ReadFile(legacy)
	if err != nil || string(old) != "legacy" {
		t.Fatalf("legacy installation changed: %q %v", old, err)
	}
	requests, err := os.ReadFile(filepath.Join(dir, "requests"))
	if err != nil || !strings.Contains(string(requests), "/releases/download/v1.2.0/") {
		t.Fatalf("wrong release selected: %s %v", requests, err)
	}
}

func TestCurrentReleaseDiscoverySkipsOtherChannelsAndPages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			items := make([]githubRelease, 100)
			for i := range items {
				items[i].TagName = fmt.Sprintf("v0.0.%d", i)
			}
			items[0] = githubRelease{TagName: "v1.100.0", Draft: true}
			items[1] = githubRelease{TagName: "v1.99.0", Prerelease: true}
			items[2] = githubRelease{TagName: "v1.9.0"}
			_ = json.NewEncoder(w).Encode(items)
			return
		}
		_ = json.NewEncoder(w).Encode([]githubRelease{{TagName: "v2.0.0"}, {TagName: "v1.10.0"}})
	}))
	defer server.Close()
	got, err := fetchLatestCurrentRelease(server.URL)
	if err != nil || got.TagName != "v1.10.0" {
		t.Fatalf("release=%q err=%v", got.TagName, err)
	}
}

func TestCurrentUpgradeRejectsLegacyVersion(t *testing.T) {
	previous := upgradeVersion
	t.Cleanup(func() { upgradeVersion = previous })
	upgradeVersion = "0.0.90"
	if err := runUpgrade(nil, nil); err == nil || !strings.Contains(err.Error(), "outside the current release channel") {
		t.Fatalf("legacy upgrade was not rejected: %v", err)
	}
}
