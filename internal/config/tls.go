package config

// This file holds the one part of the settings that is a choice of how the
// panel is served rather than a value it uses: the TLS settings, their
// validation, and the certificate cache a Let's Encrypt deployment lives in.

import (
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"strings"
)

// TLSCacheDir is where an ACME deployment keeps the certificate it obtained and
// renews it from. It is on the config volume on purpose: a cache on a scratch
// layer means a new certificate on every restart, which is how a deployment
// reaches Let's Encrypt's rate limits.
const TLSCacheDir = "/etc/amnezia/acme"

// TLSMode is how the panel is served.
type TLSMode int

const (
	// TLSOff is the default: plain HTTP, with a TLS proxy in front of it or
	// a firewall that keeps the port private.
	TLSOff TLSMode = iota
	// TLSCert is a certificate and key on disk, renewed by whatever put them
	// there (certbot, a corporate CA, an internal tool).
	TLSCert
	// TLSAcme is Let's Encrypt, obtained and renewed by the panel itself
	// over TLS-ALPN-01 on the panel's own port: no port 80, no proxy.
	TLSAcme
)

// String is how the mode is spelled in the log and in error messages.
func (m TLSMode) String() string {
	switch m {
	case TLSCert:
		return "cert"
	case TLSAcme:
		return "acme"
	case TLSOff:
		return "off"
	}

	return "unknown"
}

// TLS is how the panel terminates TLS itself, when it does.
type TLS struct {
	Mode TLSMode

	// CertFile and KeyFile are the PEM certificate (chain) and its private
	// key; TLSCert only.
	CertFile string
	KeyFile  string

	// Domain is the name the ACME certificate is issued for; TLSAcme only.
	Domain string

	// CacheDir is where an ACME deployment keeps what it obtained.
	CacheDir string

	// MinVersion is the oldest TLS version accepted, 1.2 or 1.3.
	MinVersion uint16
}

// tlsFromEnv reads the five variables. Unparsable values are kept as zero so
// that Validate can say what is wrong with them by name.
func tlsFromEnv() TLS {
	return TLS{
		Mode:       tlsMode(os.Getenv("WEB_UI_TLS_MODE")),
		CertFile:   strings.TrimSpace(os.Getenv("WEB_UI_TLS_CERT")),
		KeyFile:    strings.TrimSpace(os.Getenv("WEB_UI_TLS_KEY")),
		Domain:     strings.ToLower(strings.TrimSpace(os.Getenv("WEB_UI_TLS_DOMAIN"))),
		CacheDir:   getenv("WEB_UI_TLS_CACHE", TLSCacheDir),
		MinVersion: tlsMinVersion(os.Getenv("WEB_UI_TLS_MIN_VERSION")),
	}
}

// Validate refuses a configuration that cannot work, before the listener is
// opened rather than on the first client hello.
//
// The ACME cache directory is created here: a deployment that cannot write its
// certificates next to its state has nothing to gain from starting first and
// failing at renewal time.
func (t TLS) Validate() error {
	if t.MinVersion != tls.VersionTLS12 && t.MinVersion != tls.VersionTLS13 {
		return errors.New("WEB_UI_TLS_MIN_VERSION must be 1.2 or 1.3")
	}

	switch t.Mode {
	case TLSOff:
		return nil
	case TLSCert:
		if t.CertFile == "" || t.KeyFile == "" {
			return errors.New("WEB_UI_TLS_MODE=cert needs WEB_UI_TLS_CERT and WEB_UI_TLS_KEY")
		}
		for _, path := range []string{t.CertFile, t.KeyFile} {
			if _, err := os.Stat(path); err != nil {
				return fmt.Errorf("WEB_UI_TLS_MODE=cert: %w", err)
			}
		}
		if _, err := tls.LoadX509KeyPair(t.CertFile, t.KeyFile); err != nil {
			return fmt.Errorf("WEB_UI_TLS_MODE=cert: %w", err)
		}
		return nil
	case TLSAcme:
		if t.Domain == "" {
			return errors.New("WEB_UI_TLS_MODE=acme needs WEB_UI_TLS_DOMAIN")
		}
		if strings.ContainsAny(t.Domain, " /:") {
			return fmt.Errorf("WEB_UI_TLS_DOMAIN %q is not a host name", t.Domain)
		}
		if err := os.MkdirAll(t.CacheDir, 0o700); err != nil {
			return fmt.Errorf("WEB_UI_TLS_CACHE: %w", err)
		}
		return nil
	}

	return fmt.Errorf("WEB_UI_TLS_MODE %q is not off, cert or acme", os.Getenv("WEB_UI_TLS_MODE"))
}

// Describe is the line the panel prints at startup, or "" when there is
// nothing to say because it is serving plain HTTP.
func (t TLS) Describe() string {
	switch t.Mode {
	case TLSCert:
		return fmt.Sprintf("TLS certificate %s, minimum version %s", t.CertFile, tlsVersion(t.MinVersion))
	case TLSAcme:
		return fmt.Sprintf("Let's Encrypt for %s over TLS-ALPN-01, cached in %s, minimum version %s",
			t.Domain, t.CacheDir, tlsVersion(t.MinVersion))
	}

	return ""
}

func tlsVersion(v uint16) string {
	if v == tls.VersionTLS13 {
		return "1.3"
	}

	return "1.2"
}

func tlsMode(raw string) TLSMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "off", "none", "false", "0":
		return TLSOff
	case "cert", "custom":
		return TLSCert
	case "acme", "letsencrypt":
		return TLSAcme
	}

	return TLSMode(-1)
}

func tlsMinVersion(raw string) uint16 {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "1.2", "tls1.2":
		return tls.VersionTLS12
	case "1.3", "tls1.3":
		return tls.VersionTLS13
	}

	return 0
}
