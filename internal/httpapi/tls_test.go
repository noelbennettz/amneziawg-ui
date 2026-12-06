package httpapi

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"amneziawg-web-ui/internal/config"
)

// writePair writes a self-signed certificate and key into dir and returns their
// paths. serial is what the handshake tests look for, so a reload is visible as
// a different number.
func writePair(t *testing.T, dir string, serial int64) (string, string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: "panel.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		DNSNames:     []string{"panel.test"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}

	certFile := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write certificate: %v", err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	return certFile, keyFile
}

// handshake runs one TLS handshake against cfg and returns the serial of the
// certificate the client was shown.
func handshake(t *testing.T, cfg *tls.Config) *big.Int {
	t.Helper()

	clientConn, serverConn := net.Pipe()
	deadline := time.Now().Add(5 * time.Second)
	clientConn.SetDeadline(deadline)
	serverConn.SetDeadline(deadline)

	done := make(chan error, 1)
	go func() {
		done <- tls.Server(serverConn, cfg).Handshake()
	}()

	client := tls.Client(clientConn, &tls.Config{InsecureSkipVerify: true})
	if err := client.Handshake(); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("server handshake: %v", err)
	}
	certs := client.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		t.Fatal("the handshake showed no certificate")
	}

	return certs[0].SerialNumber
}

// The listener is configured from the settings, and the certificate it serves
// follows the files: a renewal by certbot takes effect on the next handshake,
// not at the next restart of the container.
func TestCertificateIsServedAndFollowsTheFiles(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := writePair(t, dir, 1)

	listen := ListenConfig(config.TLS{
		Mode:       config.TLSCert,
		CertFile:   certFile,
		KeyFile:    keyFile,
		MinVersion: tls.VersionTLS13,
	})
	if listen.CertFile != certFile || listen.CertKeyFile != keyFile {
		t.Errorf("the listener was given %q/%q, want %q/%q", listen.CertFile, listen.CertKeyFile, certFile, keyFile)
	}
	if listen.TLSMinVersion != tls.VersionTLS13 {
		t.Errorf("TLSMinVersion = %x, want TLS 1.3", listen.TLSMinVersion)
	}

	cfg := &tls.Config{}
	listen.TLSConfigFunc(cfg)
	if got := handshake(t, cfg); got.Int64() != 1 {
		t.Fatalf("the first handshake showed serial %v, want 1", got)
	}

	// A new pair on the same paths, with a timestamp that has moved: an
	// operator's renewal replaces the files in place.
	certFile, keyFile = writePair(t, dir, 2)
	for _, path := range []string{certFile, keyFile} {
		later := time.Now().Add(2 * time.Second)
		if err := os.Chtimes(path, later, later); err != nil {
			t.Fatalf("touch %s: %v", path, err)
		}
	}
	if got := handshake(t, cfg); got.Int64() != 2 {
		t.Errorf("the handshake after the renewal showed serial %v, want 2", got)
	}
}

// A renewal that is half-written, or a key that does not match the
// certificate, must not take a working panel down: the loader keeps what it
// already had.
func TestABrokenRenewalKeepsTheWorkingCertificate(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := writePair(t, dir, 1)

	listen := ListenConfig(config.TLS{Mode: config.TLSCert, CertFile: certFile, KeyFile: keyFile, MinVersion: tls.VersionTLS12})
	cfg := &tls.Config{}
	listen.TLSConfigFunc(cfg)
	if got := handshake(t, cfg); got.Int64() != 1 {
		t.Fatalf("the first handshake showed serial %v, want 1", got)
	}

	if err := os.WriteFile(certFile, []byte("half a certificate"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(certFile, later, later); err != nil {
		t.Fatalf("touch: %v", err)
	}
	if got := handshake(t, cfg); got.Int64() != 1 {
		t.Errorf("a broken renewal changed the certificate to serial %v", got)
	}
}

// An ACME deployment hands the listener a manager with the domain pinned: the
// certificate is only ever obtained for that name.
func TestAcmeModeConfiguresTheManager(t *testing.T) {
	cache := t.TempDir()
	listen := ListenConfig(config.TLS{Mode: config.TLSAcme, Domain: "vpn.example.com", CacheDir: cache, MinVersion: tls.VersionTLS12})
	if listen.AutoCertManager == nil {
		t.Fatal("acme mode configured no certificate manager")
	}
	if listen.CertFile != "" {
		t.Error("acme mode also set a certificate file")
	}
	if err := listen.AutoCertManager.HostPolicy(t.Context(), "other.example.com"); err == nil {
		t.Error("the manager would obtain a certificate for a name it was not given")
	}
	if err := listen.AutoCertManager.HostPolicy(t.Context(), "vpn.example.com"); err != nil {
		t.Errorf("the manager refuses its own domain: %v", err)
	}
}

// Plain HTTP is the default: nothing in the listener is touched when TLS is
// off, which is what keeps the zero-configuration path the way it was.
func TestOffModeLeavesTheListenerPlain(t *testing.T) {
	listen := ListenConfig(config.TLS{})
	if listen.CertFile != "" || listen.CertKeyFile != "" || listen.AutoCertManager != nil || listen.TLSConfigFunc != nil {
		t.Errorf("TLS off still set %+v", listen)
	}
}
