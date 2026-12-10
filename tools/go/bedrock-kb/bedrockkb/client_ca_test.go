// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bedrockkb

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
	"testing"
	"time"
)

func writeThrowawayCABundle(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "throwaway test ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write ca bundle: %v", err)
	}
	return path
}

func TestLoadAWSConfig_HonoursCustomCABundle(t *testing.T) {
	t.Setenv("AWS_CA_BUNDLE", writeThrowawayCABundle(t))
	t.Setenv(envAWSAccessKeyID, "")
	t.Setenv(envAWSSecretAccessKey, "")

	_, err := loadAWSConfig(t.Context(), awsAuth{region: "us-east-1", accessKeyID: "AKIDEXAMPLE", secretAccessKey: "secret"})
	if err != nil {
		t.Fatalf("loadAWSConfig with AWS_CA_BUNDLE: %v", err)
	}
}
