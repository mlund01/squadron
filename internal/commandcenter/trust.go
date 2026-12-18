package commandcenter

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"
)

const caFileEnv = "SQUADRON_COMMAND_CENTER_CA_FILE"

// TLSClientConfig adds an explicitly configured Command Center CA to the
// platform trust store. It never disables certificate or hostname checks.
func TLSClientConfig(path, serverCertificate string) (*tls.Config, error) {
	if serverCertificate != "" {
		if path != "" {
			return nil, errors.New("pinned server certificate cannot be combined with a CA file")
		}
		roots, err := pinnedCertificatePool(serverCertificate)
		if err != nil {
			return nil, err
		}
		block, _ := pem.Decode([]byte(serverCertificate))
		return &tls.Config{
			RootCAs: roots, MinVersion: tls.VersionTLS12,
			VerifyConnection: func(state tls.ConnectionState) error {
				if len(state.PeerCertificates) == 0 || !bytes.Equal(state.PeerCertificates[0].Raw, block.Bytes) {
					return errors.New("local Command Center certificate changed; re-enroll the worker")
				}
				return nil
			},
		}, nil
	}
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

func pinnedCertificatePool(value string) (*x509.CertPool, error) {
	block, rest := pem.Decode([]byte(value))
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 {
		return nil, errors.New("pinned server certificate must contain one PEM certificate")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil || certificate.IsCA {
		return nil, errors.New("pinned server certificate must be a valid leaf certificate")
	}
	roots := x509.NewCertPool()
	roots.AddCert(certificate)
	return roots, nil
}

func newHTTPClient(path, serverCertificate string) (*http.Client, error) {
	config, err := TLSClientConfig(path, serverCertificate)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = config
	return &http.Client{Timeout: 15 * time.Second, CheckRedirect: noRedirect, Transport: transport}, nil
}
