package commandcenter

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestLocalEnrollmentBundleRequiresLoopbackAndCertificate(t *testing.T) {
	encode := func(bundle LocalEnrollmentBundle) string {
		data, err := json.Marshal(bundle)
		if err != nil {
			t.Fatal(err)
		}
		return LocalEnrollmentPrefix + base64.RawURLEncoding.EncodeToString(data)
	}
	for _, bundle := range []LocalEnrollmentBundle{
		{URL: "wss://remote.example/ws", Invitation: "code", ServerCertificate: "bad"},
		{URL: "wss://localhost:8443/ws", Invitation: "code", ServerCertificate: "bad"},
		{URL: "wss://localhost:8443/ws", Invitation: "", ServerCertificate: "bad"},
	} {
		if _, err := ParseLocalEnrollmentBundle(encode(bundle)); err == nil {
			t.Fatalf("accepted invalid bundle for %q", bundle.URL)
		}
	}
}
