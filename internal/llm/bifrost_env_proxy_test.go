// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const unresolvableProviderHost = "llm.proxytest.invalid"

type tunnelingProxy struct {
	upstreamAddr string

	tunnelsMu sync.Mutex
	tunnels   []string
}

func (p *tunnelingProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "only CONNECT tunnels are proxied", http.StatusMethodNotAllowed)
		return
	}
	p.tunnelsMu.Lock()
	p.tunnels = append(p.tunnels, r.Host)
	p.tunnelsMu.Unlock()

	upstream, err := net.Dial("tcp", p.upstreamAddr)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	client, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = client.Close()
		_ = upstream.Close()
		return
	}
	go func() {
		_, _ = io.Copy(upstream, client)
		_ = upstream.Close()
	}()
	_, _ = io.Copy(client, upstream)
	_ = client.Close()
}

func (p *tunnelingProxy) tunnelTargets() []string {
	p.tunnelsMu.Lock()
	defer p.tunnelsMu.Unlock()
	return slices.Clone(p.tunnels)
}

func startProviderCertifiedFor(t *testing.T, host string, handler http.Handler) (srv *httptest.Server, caCertPEM string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: host},
		DNSNames:              []string{host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	srv = httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func openAICompletionOrStream(streamChunks []string) http.HandlerFunc {
	stream := streamHandler(streamChunks)
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream bool `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if body.Stream {
			stream(w, r)
			return
		}
		chatCompletionJSON(w, 1, 0)
	}
}

func onlyHTTPSProxy(t *testing.T, proxyURL string) {
	t.Helper()
	t.Setenv("HTTPS_PROXY", proxyURL)
	for _, name := range []string{"https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(name, "")
	}
}

func TestModelCallsGoThroughHTTPSProxy(t *testing.T) {
	provider, providerCA := startProviderCertifiedFor(t, unresolvableProviderHost,
		openAICompletionOrStream([]string{"through", " the", " proxy"}))
	proxy := &tunnelingProxy{upstreamAddr: provider.Listener.Addr().String()}
	proxyServer := httptest.NewServer(proxy)
	t.Cleanup(proxyServer.Close)

	onlyHTTPSProxy(t, proxyServer.URL)
	t.Setenv("OPENAI_API_KEY", "proxy-test-key")

	client, err := NewBifrostClient(t.Context(), BifrostConfig{
		Provider:  "openai",
		Model:     "test-model",
		BaseURL:   "https://" + unresolvableProviderHost + "/v1",
		CACertPEM: providerCA,
	})
	if err != nil {
		t.Fatalf("NewBifrostClient: %v", err)
	}
	t.Cleanup(client.Shutdown)
	hi := &ChatRequest{Messages: []ChatMessage{{Role: "user", Content: "Hi"}}}

	t.Run("completion", func(t *testing.T) {
		resp, err := client.ChatCompletion(t.Context(), hi)
		if err != nil {
			t.Fatalf("ChatCompletion: %v", err)
		}
		if resp.Content != "ok" {
			t.Errorf("content = %q, want %q", resp.Content, "ok")
		}
	})

	t.Run("stream", func(t *testing.T) {
		stream, err := client.ChatCompletionStream(t.Context(), hi)
		if err != nil {
			t.Fatalf("ChatCompletionStream: %v", err)
		}
		var content strings.Builder
		for chunk := range stream {
			if chunk.Err != nil {
				t.Fatalf("stream chunk: %v", chunk.Err)
			}
			content.WriteString(chunk.ContentDelta)
		}
		if content.String() != "through the proxy" {
			t.Errorf("streamed content = %q, want %q", content.String(), "through the proxy")
		}
	})

	want := unresolvableProviderHost + ":443"
	tunnels := proxy.tunnelTargets()
	if len(tunnels) == 0 || slices.ContainsFunc(tunnels, func(target string) bool { return target != want }) {
		t.Errorf("proxy tunnels = %v, want every model call tunnelled to %s", tunnels, want)
	}
}
