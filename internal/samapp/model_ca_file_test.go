// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build !windows

package samapp

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/tlsutil"
)

const caParseDeadline = 2 * time.Second

func TestParseModelConfig_OperatorAPIKeyFileIsRead(t *testing.T) {
	const secret = "sk-mounted-by-the-operator-3be17"
	path := filepath.Join(t.TempDir(), "api-key")
	if err := os.WriteFile(path, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}

	cfg, err := ParseModelConfig(map[string]any{"model": "openai/gpt-4o", "api_key_file": path}, nil)
	if err != nil {
		t.Fatalf("ParseModelConfig: %v", err)
	}
	t.Cleanup(func() { _ = os.Unsetenv(cfg.APIKeyEnvVar) })
	if got := os.Getenv(cfg.APIKeyEnvVar); got != secret {
		t.Errorf("api key = %q, want the mounted file's contents", got)
	}
}

func TestParseModelConfig_RefusesACACertificatePathThatIsNotARegularFile(t *testing.T) {
	t.Parallel()
	fifo := filepath.Join(t.TempDir(), "ca.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	oauth := func(caPath string) map[string]any {
		return map[string]any{
			"model":               "openai/gpt-4o",
			"oauth_token_url":     "https://login.example.com/oauth2/token",
			"oauth_client_id":     "client",
			"oauth_client_secret": "secret",
			"oauth_ca_cert":       caPath,
		}
	}
	cases := []struct {
		name string
		raw  map[string]any
	}{
		{"api_ca_cert is a FIFO", map[string]any{"model": "openai/gpt-4o", "api_ca_cert": fifo}},
		{"api_ca_cert is /dev/zero", map[string]any{"model": "openai/gpt-4o", "api_ca_cert": "/dev/zero"}},
		{"oauth_ca_cert is a FIFO", oauth(fifo)},
		{"oauth_ca_cert is /dev/zero", oauth("/dev/zero")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan error, 1)
			go func() {
				_, err := ParseModelConfig(tc.raw, nil)
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, tlsutil.ErrCAFileNotRegular) {
					t.Errorf("err = %v, want ErrCAFileNotRegular", err)
				}
			case <-time.After(caParseDeadline):
				releaseFIFO(fifo)
				t.Fatalf("parsing did not return within %s", caParseDeadline)
			}
		})
	}
}

func releaseFIFO(path string) {
	f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err == nil {
		_ = f.Close()
	}
}
