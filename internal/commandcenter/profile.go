// Package commandcenter manages the local connection profile for a Squadron
// worker. It is deliberately separate from project HCL because the worker
// signing key is a machine secret, not mission configuration.
package commandcenter

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mlund01/squadron-wire/v2/workeridentity"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

var ErrNotConfigured = errors.New("command center connection is not configured")

const profileFileName = "command-center.json"

type Profile struct {
	URL               string `json:"url"`
	WorkerID          string `json:"workerId"`
	PrivateKey        string `json:"privateKey"`
	CAFile            string `json:"caFile,omitempty"`
	ServerCertificate string `json:"serverCertificate,omitempty"`
	InsecureLocal     bool   `json:"insecureLocal,omitempty"`
}

func ProfilePath(home string) string {
	return filepath.Join(home, profileFileName)
}

func Load(home string) (Profile, error) {
	data, err := os.ReadFile(ProfilePath(home))
	if errors.Is(err, os.ErrNotExist) {
		return Profile{}, ErrNotConfigured
	}
	if err != nil {
		return Profile{}, fmt.Errorf("read command center profile: %w", err)
	}

	var profile Profile
	if err := json.Unmarshal(data, &profile); err != nil {
		return Profile{}, fmt.Errorf("decode command center profile: %w", err)
	}
	if err := profile.Validate(); err != nil {
		return Profile{}, err
	}
	return profile, nil
}

func (p Profile) Validate() error {
	u, err := url.Parse(p.URL)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "/ws" || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "wss" && !(p.InsecureLocal && u.Scheme == "ws" && isLoopbackHost(u.Hostname()))) ||
		(p.InsecureLocal && u.Scheme != "ws") {
		return fmt.Errorf("command center profile: a secure WebSocket URL ending in /ws is required")
	}
	if p.InsecureLocal && (p.CAFile != "" || p.ServerCertificate != "") {
		return errors.New("command center profile: local HTTP cannot use TLS certificates")
	}
	if strings.TrimSpace(p.WorkerID) == "" {
		return fmt.Errorf("command center profile: worker ID is required")
	}
	data, err := base64.RawStdEncoding.DecodeString(p.PrivateKey)
	if err != nil {
		return fmt.Errorf("command center profile: invalid private key")
	}
	if _, err := workeridentity.ParsePrivateKey(data); err != nil {
		return fmt.Errorf("command center profile: invalid private key")
	}
	if p.ServerCertificate != "" {
		if p.CAFile != "" || !isLoopbackHost(u.Hostname()) {
			return fmt.Errorf("command center profile: pinned server certificate is only supported for loopback connections")
		}
		if _, err := pinnedCertificatePool(p.ServerCertificate); err != nil {
			return fmt.Errorf("command center profile: %w", err)
		}
	}
	return nil
}

func Save(home string, profile Profile) error {
	if err := profile.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return fmt.Errorf("create Squadron home: %w", err)
	}

	data, err := json.Marshal(profile)
	if err != nil {
		return fmt.Errorf("encode command center profile: %w", err)
	}
	temporary, err := os.CreateTemp(home, profileFileName+"-*")
	if err != nil {
		return fmt.Errorf("create command center profile: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0600); err != nil {
		temporary.Close()
		return fmt.Errorf("secure command center profile: %w", err)
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write command center profile: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close command center profile: %w", err)
	}
	if err := os.Rename(temporaryPath, ProfilePath(home)); err != nil {
		return fmt.Errorf("install command center profile: %w", err)
	}
	return os.Chmod(ProfilePath(home), 0600)
}
