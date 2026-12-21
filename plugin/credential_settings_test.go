package plugin

import (
	"context"
	sdk "github.com/mlund01/squadron-sdk/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"testing"
)

type oldSDKProvider struct{}

func (oldSDKProvider) Configure(map[string]string) error                    { return nil }
func (oldSDKProvider) Call(context.Context, string, string) (string, error) { return "", nil }
func (oldSDKProvider) GetToolInfo(string) (*sdk.ToolInfo, error)            { return nil, nil }
func (oldSDKProvider) ListTools() ([]*sdk.ToolInfo, error)                  { return nil, nil }

type unimplementedSDKProvider struct{ oldSDKProvider }

func (unimplementedSDKProvider) CredentialSettings() ([]string, error) {
	return nil, status.Error(codes.Unimplemented, "old plugin")
}

type declaredSDKProvider struct{ oldSDKProvider }

func (declaredSDKProvider) CredentialSettings() ([]string, error) { return []string{"api_key"}, nil }
func TestCredentialSettingsOldPluginsFailClosed(t *testing.T) {
	for _, provider := range []sdk.ToolProvider{oldSDKProvider{}, unimplementedSDKProvider{}} {
		names, err := (&sdkProviderWrapper{impl: provider}).CredentialSettings()
		if err != nil || len(names) != 0 {
			t.Fatalf("old plugin advertised credentials: %v %v", names, err)
		}
	}
	names, err := (&sdkProviderWrapper{impl: declaredSDKProvider{}}).CredentialSettings()
	if err != nil || len(names) != 1 || names[0] != "api_key" {
		t.Fatalf("credential declaration missing: %v %v", names, err)
	}
}
