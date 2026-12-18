package commandcenter

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

const LocalEnrollmentPrefix = "squadron-enroll-v1:"

type LocalEnrollmentBundle struct {
	URL               string `json:"commandCenterURL"`
	Invitation        string `json:"enrollmentSecret"`
	ServerCertificate string `json:"serverCertificate"`
}

func ParseLocalEnrollmentBundle(value string) (LocalEnrollmentBundle, error) {
	if !strings.HasPrefix(value, LocalEnrollmentPrefix) || len(value) > 8192 {
		return LocalEnrollmentBundle{}, errors.New("invalid local enrollment bundle")
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(value, LocalEnrollmentPrefix))
	if err != nil {
		return LocalEnrollmentBundle{}, errors.New("invalid local enrollment bundle")
	}
	var bundle LocalEnrollmentBundle
	if json.Unmarshal(data, &bundle) != nil || bundle.Invitation == "" || bundle.ServerCertificate == "" {
		return LocalEnrollmentBundle{}, errors.New("invalid local enrollment bundle")
	}
	parsed, err := url.Parse(bundle.URL)
	if err != nil || !isLoopbackHost(parsed.Hostname()) {
		return LocalEnrollmentBundle{}, errors.New("local enrollment requires a loopback WebSocket URL")
	}
	if _, err := HTTPSBase(bundle.URL); err != nil {
		return LocalEnrollmentBundle{}, err
	}
	if _, err := pinnedCertificatePool(bundle.ServerCertificate); err != nil {
		return LocalEnrollmentBundle{}, err
	}
	return bundle, nil
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}
