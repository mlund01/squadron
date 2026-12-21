package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompatibleReleaseTags(t *testing.T) {
	for _, test := range []struct {
		tag     string
		allowed bool
	}{
		{"v0.0.0", true}, {"v0.0.88", true}, {"v0.0.100", true},
		{"v0.1.0", false}, {"v1.0.0", false}, {"v2.0.0", false},
		{"v0.0.89-rc.1", false}, {"v0.0.89+build", false}, {"v0.0.089", false},
		{"0.0.89", false}, {"v0.0.89/../x", false}, {"latest", false},
	} {
		t.Run(test.tag, func(t *testing.T) {
			if got := requireCompatibleRelease(test.tag) == nil; got != test.allowed {
				t.Fatalf("requireCompatibleRelease(%q) allowed=%v, want %v", test.tag, got, test.allowed)
			}
		})
	}
}

func TestUpgradeRejectsExplicitOtherReleaseLine(t *testing.T) {
	previous := upgradeVersion
	t.Cleanup(func() { upgradeVersion = previous })
	for _, version := range []string{"0.1.0", "v1.0.0", "2.0.0"} {
		upgradeVersion = version
		if err := runUpgrade(nil, nil); err == nil || !strings.Contains(err.Error(), "outside the supported 0.0.x") {
			t.Fatalf("upgrade %q was not rejected before release lookup: %v", version, err)
		}
	}
}

func TestInstallerRejectsIncompatibleReleasesBeforeDownload(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
	}{
		{name: "latest endpoint", args: nil},
		{name: "explicit version", args: []string{"v0.1.0"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			logPath := filepath.Join(dir, "requests")
			fakeCurl := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$FAKE_CURL_LOG\"\nprintf '{\\\"tag_name\\\":\\\"v1.0.0\\\"}\\n'\n"
			if err := os.WriteFile(filepath.Join(dir, "curl"), []byte(fakeCurl), 0755); err != nil {
				t.Fatal(err)
			}
			command := exec.Command("bash", append([]string{"../install.sh"}, test.args...)...)
			command.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "HOME="+dir, "INSTALL_DIR="+filepath.Join(dir, "bin"), "FAKE_CURL_LOG="+logPath)
			output, err := command.CombinedOutput()
			if err == nil || !strings.Contains(string(output), "outside the supported 0.0.x") {
				t.Fatalf("installer accepted incompatible version: %v %s", err, output)
			}
			requests, readErr := os.ReadFile(logPath)
			if readErr != nil && !os.IsNotExist(readErr) {
				t.Fatal(readErr)
			}
			if strings.Contains(string(requests), "/releases/download/") {
				t.Fatal("installer attempted to download an incompatible release")
			}
		})
	}
}

func TestFetchLatestCompatibleReleaseAcrossPages(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.RawQuery)
		if r.URL.Query().Get("page") == "1" {
			items := make([]githubRelease, 100)
			for i := range items {
				items[i].TagName = fmt.Sprintf("v2.0.%d", i)
			}
			items[0] = githubRelease{TagName: "v0.0.101", Prerelease: true}
			items[1] = githubRelease{TagName: "v0.0.102", Draft: true}
			items[2] = githubRelease{TagName: "v0.0.99"}
			_ = json.NewEncoder(w).Encode(items)
			return
		}
		_ = json.NewEncoder(w).Encode([]githubRelease{{TagName: "v0.1.999"}, {TagName: "v0.0.100"}, {TagName: "v1.0.0"}})
	}))
	defer server.Close()
	got, err := fetchLatestCompatibleRelease(server.URL)
	if err != nil || got.TagName != "v0.0.100" || len(requests) != 2 {
		t.Fatalf("got release=%q requests=%v err=%v", got.TagName, requests, err)
	}
}

func TestFetchLatestCompatibleReleaseFailsClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"tag_name":"v1.0.0"},{"tag_name":"v0.0.99","prerelease":true}]`))
	}))
	defer server.Close()
	if _, err := fetchLatestCompatibleRelease(server.URL); err == nil || !strings.Contains(err.Error(), "no stable 0.0.x") {
		t.Fatalf("expected no compatible release error, got %v", err)
	}
}
