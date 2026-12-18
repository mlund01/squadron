package commandcenter

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"
)

const caFileEnv = "SQUADRON_COMMAND_CENTER_CA_FILE"

// TLSClientConfig adds an explicitly configured Command Center CA to the
// platform trust store. It never disables certificate or hostname checks.
func TLSClientConfig(path string) (*tls.Config, error) {
	if path == "" {
		path = os.Getenv(caFileEnv)
	}
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("Command Center CA file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("Command Center CA file must be a regular PEM file at most 1 MiB")
	}
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read Command Center CA file: %w", err)
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("load system CAs: %w", err)
	}
	if !roots.AppendCertsFromPEM(pem) {
		return nil, errors.New("Command Center CA file contains no certificates")
	}
	return &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, nil
}

func newHTTPClient(path string) (*http.Client, error) {
	config, err := TLSClientConfig(path)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = config
	return &http.Client{Timeout: 15 * time.Second, CheckRedirect: noRedirect, Transport: transport}, nil
}
