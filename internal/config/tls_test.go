package config

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TLS is off unless it is asked for: the zero-configuration path is plain HTTP
// with a proxy or a firewall in front, exactly as before.
func TestTLSIsOffByDefault(t *testing.T) {
	t.Setenv("WEB_UI_TLS_MODE", "")
	tlsSettings := tlsFromEnv()
	if tlsSettings.Mode != TLSOff {
		t.Errorf("Mode = %v, want off", tlsSettings.Mode)
	}
	if err := tlsSettings.Validate(); err != nil {
		t.Errorf("Validate on the default = %v, want nil", err)
	}
	if tlsSettings.Describe() != "" {
		t.Errorf("Describe = %q, want nothing to say", tlsSettings.Describe())
	}
	if tlsSettings.MinVersion != tls.VersionTLS12 {
		t.Errorf("MinVersion = %x, want TLS 1.2 by default", tlsSettings.MinVersion)
	}
}

func TestTLSModeNames(t *testing.T) {
	cases := map[string]TLSMode{
		"":            TLSOff,
		"off":         TLSOff,
		"none":        TLSOff,
		"cert":        TLSCert,
		"custom":      TLSCert,
		"acme":        TLSAcme,
		"letsencrypt": TLSAcme,
		" ACME ":      TLSAcme,
		"nonsense":    TLSMode(-1),
	}
	for raw, want := range cases {
		t.Setenv("WEB_UI_TLS_MODE", raw)
		if got := tlsFromEnv().Mode; got != want {
			t.Errorf("tlsFromEnv with WEB_UI_TLS_MODE=%q = %v, want %v", raw, got, want)
		}
	}
}

// A configuration that cannot work is refused at startup rather than on the
// first client hello.
func TestTLSValidate(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	for _, path := range []string{certFile, keyFile} {
		if err := os.WriteFile(path, []byte("not a certificate"), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	cases := []struct {
		name string
		tls  TLS
		want string
	}{
		{"unknown mode", TLS{Mode: TLSMode(-1), MinVersion: tls.VersionTLS12}, "not off, cert or acme"},
		{"acme without a domain", TLS{Mode: TLSAcme, MinVersion: tls.VersionTLS12}, "WEB_UI_TLS_DOMAIN"},
		{"cert without files", TLS{Mode: TLSCert, MinVersion: tls.VersionTLS12}, "WEB_UI_TLS_CERT"},
		{"cert without a key", TLS{Mode: TLSCert, CertFile: certFile, MinVersion: tls.VersionTLS12}, "WEB_UI_TLS_KEY"},
		{"cert that does not parse", TLS{Mode: TLSCert, CertFile: certFile, KeyFile: keyFile, MinVersion: tls.VersionTLS12}, "cert"},
		{"missing file", TLS{Mode: TLSCert, CertFile: filepath.Join(dir, "gone.pem"), KeyFile: keyFile, MinVersion: tls.VersionTLS12}, "gone.pem"},
		{"min version", TLS{Mode: TLSOff, MinVersion: 0}, "WEB_UI_TLS_MIN_VERSION"},
	}
	for _, tc := range cases {
		err := tc.tls.Validate()
		if err == nil {
			t.Errorf("%s: Validate = nil, want an error", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Validate = %q, want it to mention %q", tc.name, err, tc.want)
		}
	}
}

// An ACME deployment creates its cache directory at startup: a deployment that
// cannot write its certificates is better refused now than at renewal time.
func TestTLSValidateCreatesTheAcmeCache(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "acme")
	tlsSettings := TLS{Mode: TLSAcme, Domain: "vpn.example.com", CacheDir: cache, MinVersion: tls.VersionTLS12}
	if err := tlsSettings.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	info, err := os.Stat(cache)
	if err != nil {
		t.Fatalf("stat %s: %v", cache, err)
	}
	if !info.IsDir() {
		t.Errorf("%s is not a directory", cache)
	}
}

func TestTLSMinVersionNames(t *testing.T) {
	cases := map[string]uint16{
		"":       tls.VersionTLS12,
		"1.2":    tls.VersionTLS12,
		"TLS1.2": tls.VersionTLS12,
		"1.3":    tls.VersionTLS13,
		"tls1.3": tls.VersionTLS13,
		"1.0":    0,
	}
	for raw, want := range cases {
		t.Setenv("WEB_UI_TLS_MIN_VERSION", raw)
		if got := tlsFromEnv().MinVersion; got != want {
			t.Errorf("WEB_UI_TLS_MIN_VERSION=%q parsed as %x, want %x", raw, got, want)
		}
	}
}
