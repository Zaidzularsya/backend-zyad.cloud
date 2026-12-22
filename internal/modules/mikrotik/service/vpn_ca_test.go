package service

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadVPNCA(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := LoadVPNCA(""); err == nil || !strings.Contains(err.Error(), "MIKROTIK_VPN_OPENVPN_CA_FILE") {
		t.Fatalf("empty path: %v", err)
	}
	if _, err := LoadVPNCA(filepath.Join(dir, "missing.pem")); err == nil || !strings.Contains(err.Error(), "MIKROTIK_VPN_OPENVPN_CA_FILE") {
		t.Fatalf("missing file: %v", err)
	}
	if _, err := LoadVPNCA(write("bad.pem", "SENSITIVE-NOT-A-CERT")); err == nil ||
		!strings.Contains(err.Error(), "MIKROTIK_VPN_OPENVPN_CA_FILE") || strings.Contains(err.Error(), "SENSITIVE") {
		t.Fatalf("invalid file: %v", err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "example-ca"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	good := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	if got, err := LoadVPNCA(write("ok.pem", good)); err != nil || got != good {
		t.Fatalf("valid CA: %v", err)
	}
}
