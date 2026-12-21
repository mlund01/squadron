package commandcenter

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/mlund01/squadron-wire/v2/workeridentity"
)

func HTTPSBase(websocketURL string) (string, error) {
	return HTTPBase(websocketURL, false)
}

func HTTPBase(websocketURL string, insecureLocal bool) (string, error) {
	u, err := url.Parse(websocketURL)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "/ws" || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("a secure Command Center WebSocket URL ending in /ws is required")
	}
	if insecureLocal && u.Scheme == "ws" && isLoopbackHost(u.Hostname()) {
		return "http://" + u.Host, nil
	}
	if insecureLocal {
		return "", errors.New("local HTTP worker transport requires a loopback WebSocket URL")
	}
	if u.Scheme != "wss" {
		return "", errors.New("a secure Command Center WebSocket URL ending in /ws is required")
	}
	return "https://" + u.Host, nil
}

func NewWorkerPairingCode() (string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(secret), nil
}

// Enroll generates the signing key on the worker. Only its public half and a
// one-time invitation leave the machine; the private half is saved locally.
type pendingEnrollment struct {
	URL        string   `json:"url"`
	SecretHash [32]byte `json:"secretHash"`
	RequestID  string   `json:"requestId"`
	PrivateKey string   `json:"privateKey"`
}

func Enroll(ctx context.Context, home, websocketURL, invitation string) (Profile, error) {
	client, err := newHTTPClient("", "")
	if err != nil {
		return Profile{}, err
	}
	return EnrollWithHTTPClient(ctx, home, websocketURL, invitation, client)
}

// EnrollWithPinnedCertificate trusts one local server leaf certificate for
// enrollment and future connections. No OS trust-store change is required.
func EnrollWithPinnedCertificate(ctx context.Context, home, websocketURL, invitation, certificatePEM string) (Profile, error) {
	u, err := url.Parse(websocketURL)
	if err != nil || !isLoopbackHost(u.Hostname()) {
		return Profile{}, errors.New("pinned certificate enrollment requires a loopback WebSocket URL")
	}
	client, err := newHTTPClient("", certificatePEM)
	if err != nil {
		return Profile{}, err
	}
	return enrollWithHTTPClient(ctx, home, websocketURL, invitation, client, certificatePEM, false)
}

func EnrollLocal(ctx context.Context, home, websocketURL, pairingCode string) (Profile, error) {
	if _, err := HTTPBase(websocketURL, true); err != nil {
		return Profile{}, err
	}
	client, err := newHTTPClient("", "")
	if err != nil {
		return Profile{}, err
	}
	return enrollWithHTTPClient(ctx, home, websocketURL, pairingCode, client, "", true)
}

func EnrollWithHTTPClient(ctx context.Context, home, websocketURL, invitation string, client *http.Client) (Profile, error) {
	return enrollWithHTTPClient(ctx, home, websocketURL, invitation, client, "", false)
}

func enrollWithHTTPClient(ctx context.Context, home, websocketURL, invitation string, client *http.Client, certificatePEM string, insecureLocal bool) (Profile, error) {
	if client == nil {
		return Profile{}, errors.New("HTTP client is required")
	}
	base, err := HTTPBase(websocketURL, insecureLocal)
	if err != nil {
		return Profile{}, err
	}
	pendingPath := filepath.Join(home, "command-center-enrollment.json")
	secretHash := sha256.Sum256([]byte(invitation))
	var pending pendingEnrollment
	if data, readErr := os.ReadFile(pendingPath); readErr == nil {
		_ = json.Unmarshal(data, &pending)
	}
	var key *ecdsa.PrivateKey
	if pending.URL == websocketURL && pending.SecretHash == secretHash && pending.RequestID != "" {
		private, decodeErr := base64.RawStdEncoding.DecodeString(pending.PrivateKey)
		if decodeErr == nil {
			key, _ = workeridentity.ParsePrivateKey(private)
		}
	}
	if key == nil {
		key, err = workeridentity.GenerateKey()
		if err != nil {
			return Profile{}, err
		}
		private, err := workeridentity.MarshalPrivateKey(key)
		if err != nil {
			return Profile{}, err
		}
		pending = pendingEnrollment{URL: websocketURL, SecretHash: secretHash, RequestID: uuid.NewString(), PrivateKey: base64.RawStdEncoding.EncodeToString(private)}
		if err := os.MkdirAll(home, 0700); err != nil {
			return Profile{}, err
		}
		file, err := os.CreateTemp(home, "command-center-enrollment-*")
		if err != nil {
			return Profile{}, err
		}
		defer os.Remove(file.Name())
		if err := file.Chmod(0600); err != nil {
			file.Close()
			return Profile{}, err
		}
		if err := json.NewEncoder(file).Encode(pending); err != nil {
			file.Close()
			return Profile{}, err
		}
		if err := file.Close(); err != nil {
			return Profile{}, err
		}
		if err := os.Rename(file.Name(), pendingPath); err != nil {
			return Profile{}, err
		}
	}
	public, err := workeridentity.PublicJWK(key)
	if err != nil {
		return Profile{}, err
	}
	body, err := json.Marshal(map[string]any{"enrollmentSecret": invitation, "requestId": pending.RequestID, "publicJwk": public, "supportedProtocolVersions": []int{1}})
	if err != nil {
		return Profile{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/internal/worker/enroll", bytes.NewReader(body))
	if err != nil {
		return Profile{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return Profile{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Profile{}, workerResponseError(response, "worker enrollment")
	}
	var result struct {
		WorkerID                string `json:"workerId"`
		SelectedProtocolVersion int    `json:"selectedProtocolVersion"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&result) != nil || result.WorkerID == "" || result.SelectedProtocolVersion != 1 {
		return Profile{}, errors.New("invalid worker enrollment response")
	}
	private, err := workeridentity.MarshalPrivateKey(key)
	if err != nil {
		return Profile{}, err
	}
	caFile := os.Getenv(caFileEnv)
	if certificatePEM != "" || insecureLocal {
		caFile = ""
	}
	if caFile != "" {
		caFile, err = filepath.Abs(caFile)
		if err != nil {
			return Profile{}, fmt.Errorf("resolve Command Center CA file: %w", err)
		}
	}
	profile := Profile{URL: websocketURL, WorkerID: result.WorkerID, PrivateKey: base64.RawStdEncoding.EncodeToString(private), CAFile: caFile, ServerCertificate: certificatePEM, InsecureLocal: insecureLocal}
	return profile, profile.Validate()
}

func ClearPendingEnrollment(home string) error {
	err := os.Remove(filepath.Join(home, "command-center-enrollment.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

type Identity struct {
	workerID  string
	key       *ecdsa.PrivateKey
	base      string
	client    *http.Client
	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

func NewIdentity(profile Profile) (*Identity, error) {
	client, err := newHTTPClient(profile.CAFile, profile.ServerCertificate)
	if err != nil {
		return nil, err
	}
	return NewIdentityWithHTTPClient(profile, client)
}

func NewIdentityWithHTTPClient(profile Profile, client *http.Client) (*Identity, error) {
	if err := profile.Validate(); err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("HTTP client is required")
	}
	base, _ := HTTPBase(profile.URL, profile.InsecureLocal)
	private, _ := base64.RawStdEncoding.DecodeString(profile.PrivateKey)
	key, _ := workeridentity.ParsePrivateKey(private)
	return &Identity{workerID: profile.WorkerID, key: key, base: base, client: client}, nil
}

// Headers returns a fresh DPoP proof for exactly this HTTP request. For a
// WebSocket upgrade, pass its HTTPS equivalent ending in /ws.
func (i *Identity) Headers(ctx context.Context, method, requestURL string) (http.Header, error) {
	token, err := i.accessToken(ctx)
	if err != nil {
		return nil, err
	}
	proof, err := workeridentity.SignDPoPProof(i.key, method, requestURL, token, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	headers := make(http.Header)
	headers.Set("Authorization", "DPoP "+token)
	headers.Set("DPoP", proof)
	return headers, nil
}

func (i *Identity) accessToken(ctx context.Context) (string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.token != "" && time.Until(i.expiresAt) > 30*time.Second {
		return i.token, nil
	}
	endpoint := i.base + "/internal/worker/token"
	now := time.Now().UTC()
	assertion, err := workeridentity.SignClientAssertion(i.key, i.workerID, endpoint, now)
	if err != nil {
		return "", err
	}
	proof, err := workeridentity.SignDPoPProof(i.key, http.MethodPost, endpoint, "", now)
	if err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type":            {"client_credentials"},
		"client_id":             {i.workerID},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {assertion},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("DPoP", proof)
	response, err := i.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("worker token exchange: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", workerResponseError(response, "worker token exchange")
	}
	var result struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(&result) != nil || result.AccessToken == "" || !strings.EqualFold(result.TokenType, "DPoP") || result.ExpiresIn <= 0 || result.ExpiresIn > 300 {
		return "", errors.New("invalid worker token response")
	}
	i.token, i.expiresAt = result.AccessToken, now.Add(time.Duration(result.ExpiresIn)*time.Second)
	return i.token, nil
}

func workerResponseError(response *http.Response, operation string) error {
	var result struct {
		Error string `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 1024)).Decode(&result) == nil && result.Error != "" {
		return fmt.Errorf("%s: %s (HTTP %d)", operation, strings.ReplaceAll(result.Error, "_", " "), response.StatusCode)
	}
	return fmt.Errorf("%s rejected (HTTP %d)", operation, response.StatusCode)
}
