// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials/ec2rolecreds"
	"github.com/aws/aws-sdk-go-v2/credentials/endpointcreds"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const (
	testSigV4Service   = "context-mcp"
	testSigV4Region    = "us-east-1"
	testSigV4AccessKey = "AKIDEXAMPLEACCESSKEY"
	testSigV4Secret    = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	amzDateLayout      = "20060102T150405Z"
	testSigV4URL       = "https://context-mcp.us-east-1.api.aws/mcp"
)

var awsContextToolNames = []string{
	"context___AgenticRetrieve",
	"context___ExecuteSql",
	"context___GetAgentContext",
	"context___ListAgentContexts",
	"context___SearchAgentContext",
	"context___TraverseAgentContext",
}

func sigV4ToolsetRaw(url string, auth map[string]any) map[string]any {
	return map[string]any{
		"tool_type": "mcp",
		"connection_params": map[string]any{
			"type": "streamable-http",
			"url":  url,
			"auth": auth,
		},
	}
}

func sigV4ToolsetRawForTestServer(auth map[string]any) map[string]any {
	raw := sigV4ToolsetRaw(testSigV4URL, auth)
	raw["connection_params"].(map[string]any)["ssl_config"] = map[string]any{"verify": false}
	return raw
}

func routeToTestServer(cfg *ToolsetConfig, ts *httptest.Server) {
	addr := ts.Listener.Addr().String()
	var dialer net.Dialer
	cfg.dialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, addr)
	}
}

func parseSigV4ConfigForTestServer(t *testing.T, ts *httptest.Server, raw map[string]any) *ToolsetConfig {
	t.Helper()
	cfg, err := ParseToolsetConfig(raw)
	if err != nil {
		t.Fatalf("ParseToolsetConfig: %v", err)
	}
	routeToTestServer(cfg, ts)
	return cfg
}

func staticKeySigV4Auth(secret string) map[string]any {
	return map[string]any{
		"type":                  AuthTypeAWSSigV4,
		"service":               testSigV4Service,
		"region":                testSigV4Region,
		"aws_access_key_id":     testSigV4AccessKey,
		"aws_secret_access_key": secret,
	}
}

func TestParseAWSSigV4AuthAcceptsEachCredentialSource(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		auth map[string]any
		want AWSSigV4Config
	}{
		{
			name: "default credential chain",
			auth: map[string]any{"type": AuthTypeAWSSigV4, "service": testSigV4Service, "region": testSigV4Region},
			want: AWSSigV4Config{Service: testSigV4Service, Region: testSigV4Region},
		},
		{
			name: "static access key",
			auth: staticKeySigV4Auth(testSigV4Secret),
			want: AWSSigV4Config{Service: testSigV4Service, Region: testSigV4Region,
				AccessKeyID: testSigV4AccessKey, SecretAccessKey: testSigV4Secret},
		},
		{
			name: "assumed role with external id",
			auth: map[string]any{
				"type": AuthTypeAWSSigV4, "service": testSigV4Service, "region": testSigV4Region,
				"role_arn": "arn:aws:iam::111122223333:role/ContextReader", "external_id": "ext-123", "session_name": "sam",
			},
			want: AWSSigV4Config{Service: testSigV4Service, Region: testSigV4Region,
				RoleARN: "arn:aws:iam::111122223333:role/ContextReader", ExternalID: "ext-123", SessionName: "sam"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseToolsetConfig(sigV4ToolsetRaw("https://context-mcp.us-east-1.api.aws/mcp", tc.auth))
			if err != nil {
				t.Fatalf("ParseToolsetConfig: %v", err)
			}
			if cfg.SigV4 == nil || *cfg.SigV4 != tc.want {
				t.Errorf("SigV4 = %+v, want %+v", cfg.SigV4, tc.want)
			}
			if !connectsDirectly(cfg) {
				t.Error("a SigV4 entry must connect directly: Bifrost cannot sign each request")
			}
		})
	}
}

func TestParseAWSSigV4AuthRejectsIncompleteOrConflictingSettings(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		mutate  func(raw map[string]any)
		wantErr string
	}{
		{
			name: "missing service and region",
			mutate: func(raw map[string]any) {
				raw["connection_params"].(map[string]any)["auth"] = map[string]any{"type": AuthTypeAWSSigV4}
			},
			wantErr: "missing required service and region",
		},
		{
			name: "access key without secret",
			mutate: func(raw map[string]any) {
				delete(raw["connection_params"].(map[string]any)["auth"].(map[string]any), "aws_secret_access_key")
			},
			wantErr: "must be set together",
		},
		{
			name: "access key placeholders that expanded to empty values",
			mutate: func(raw map[string]any) {
				auth := raw["connection_params"].(map[string]any)["auth"].(map[string]any)
				auth["aws_access_key_id"] = ""
				auth["aws_secret_access_key"] = " "
			},
			wantErr: "present but empty",
		},
		{
			name: "external id without role",
			mutate: func(raw map[string]any) {
				raw["connection_params"].(map[string]any)["auth"].(map[string]any)["external_id"] = "ext-123"
			},
			wantErr: "need role_arn",
		},
		{
			name: "top-level oauth block",
			mutate: func(raw map[string]any) {
				raw["auth"] = map[string]any{"type": "oauth2"}
			},
			wantErr: "cannot be combined with a top-level auth block",
		},
		{
			name: "sigv4 placed in the top-level auth block",
			mutate: func(raw map[string]any) {
				delete(raw["connection_params"].(map[string]any), "auth")
				raw["auth"] = staticKeySigV4Auth(testSigV4Secret)
			},
			wantErr: "belongs under connection_params.auth",
		},
		{
			name: "static authorization header",
			mutate: func(raw map[string]any) {
				raw["connection_params"].(map[string]any)["headers"] = map[string]any{"authorization": "Bearer x"}
			},
			wantErr: "signs the Authorization header itself",
		},
		{
			name:    "plain http url",
			mutate:  setSigV4URL("http://context-mcp.us-east-1.api.aws/mcp"),
			wantErr: "needs an https url",
		},
		{
			name:    "host outside AWS",
			mutate:  setSigV4URL("https://mcp.example.com/mcp"),
			wantErr: "signs only for AWS endpoints",
		},
		{
			name:    "AWS suffix inside another domain",
			mutate:  setSigV4URL("https://context-mcp.us-east-1.api.aws.example.com/mcp"),
			wantErr: "signs only for AWS endpoints",
		},
		{
			name:    "lookalike suffix without the dot",
			mutate:  setSigV4URL("https://evilamazonaws.com/mcp"),
			wantErr: "signs only for AWS endpoints",
		},
		{
			name:    "loopback address",
			mutate:  setSigV4URL("https://127.0.0.1:8443/mcp"),
			wantErr: "signs only for AWS endpoints",
		},
		{
			name:    "dotted capital I that lowercases to an AWS suffix",
			mutate:  setSigV4URL("https://context-mcp.us-east-1.ap\u0130.aws/mcp"),
			wantErr: "needs an ASCII host",
		},
		{
			name:    "Kelvin sign that lowercases to an AWS suffix",
			mutate:  setSigV4URL("https://bucket.s3.amazonaws.com\u212A.example/mcp"),
			wantErr: "needs an ASCII host",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := sigV4ToolsetRaw("https://context-mcp.us-east-1.api.aws/mcp", staticKeySigV4Auth(testSigV4Secret))
			tc.mutate(raw)
			if err := ValidateToolsetConfig(raw); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("ValidateToolsetConfig error = %v, want one containing %q", err, tc.wantErr)
			}
		})
	}
}

func setSigV4URL(url string) func(raw map[string]any) {
	return func(raw map[string]any) {
		raw["connection_params"].(map[string]any)["url"] = url
	}
}

func TestSigV4AcceptsEachAWSEndpointSuffix(t *testing.T) {
	t.Parallel()
	for _, url := range []string{
		"https://context-mcp.us-east-1.api.aws/mcp",
		"https://bedrock-runtime.us-west-2.amazonaws.com/mcp",
		"https://service.cn-north-1.amazonaws.com.cn/mcp",
		"https://Context-MCP.US-East-1.API.AWS./mcp",
		"https://context-mcp.us-east-1.api.aws:8443/mcp",
	} {
		t.Run(url, func(t *testing.T) {
			cfg, err := ParseToolsetConfig(sigV4ToolsetRaw(url, staticKeySigV4Auth(testSigV4Secret)))
			if err != nil {
				t.Fatalf("ParseToolsetConfig: %v", err)
			}
			if _, err := cfg.BuildHTTPClient(); err != nil {
				t.Errorf("BuildHTTPClient: %v", err)
			}
		})
	}
}

func TestSigV4EntriesForDifferentRolesNeverShareAClient(t *testing.T) {
	t.Parallel()
	roleAuth := func(role string) map[string]any {
		return map[string]any{"type": AuthTypeAWSSigV4, "service": testSigV4Service, "region": testSigV4Region, "role_arn": role}
	}
	a, err := ParseToolsetConfig(sigV4ToolsetRaw("https://context-mcp.us-east-1.api.aws/mcp", roleAuth("arn:aws:iam::111122223333:role/A")))
	if err != nil {
		t.Fatalf("ParseToolsetConfig a: %v", err)
	}
	b, err := ParseToolsetConfig(sigV4ToolsetRaw("https://context-mcp.us-east-1.api.aws/mcp", roleAuth("arn:aws:iam::111122223333:role/B")))
	if err != nil {
		t.Fatalf("ParseToolsetConfig b: %v", err)
	}
	if a.ClientID == b.ClientID {
		t.Errorf("both roles map to client %q; a shared client would sign every call as one role", a.ClientID)
	}
}

type sigV4Rejections struct {
	signedWithTestKey atomic.Int32
	unsigned          atomic.Int32
}

func (r *sigV4Rejections) total() int32 { return r.signedWithTestKey.Load() + r.unsigned.Load() }

func (r *sigV4Rejections) record(req *http.Request) {
	if strings.HasPrefix(req.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential="+testSigV4AccessKey+"/") {
		r.signedWithTestKey.Add(1)
		return
	}
	r.unsigned.Add(1)
}

func newSigV4ProtectedMCPServer(t *testing.T) (*httptest.Server, *sigV4Rejections) {
	t.Helper()
	srv := server.NewMCPServer("aws-context-double", "1.0.0",
		server.WithToolCapabilities(true), server.WithPaginationLimit(4))
	for _, name := range awsContextToolNames {
		srv.AddTool(mcpgo.NewTool(name, mcpgo.WithDescription("AWS Context operation "+name)),
			func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
				return mcpgo.NewToolResultText("answered " + name), nil
			})
	}
	rejected := &sigV4Rejections{}
	mcpHandler := server.NewStreamableHTTPServer(srv, server.WithAllowedHosts("context-mcp.us-east-1.api.aws"))
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !carriesValidSigV4(r) {
			rejected.record(r)
			http.Error(w, "signature does not match", http.StatusForbidden)
			return
		}
		mcpHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts, rejected
}

func carriesValidSigV4(r *http.Request) bool {
	authorization := r.Header.Get("Authorization")
	signedAt, err := time.Parse(amzDateLayout, r.Header.Get("X-Amz-Date"))
	if err != nil || authorization == "" {
		return false
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))

	replay, err := http.NewRequestWithContext(r.Context(), r.Method, "http://"+r.Host+r.URL.RequestURI(), bytes.NewReader(body))
	if err != nil {
		return false
	}
	for _, name := range signedHeaderNames(authorization) {
		if name != "host" {
			replay.Header[http.CanonicalHeaderKey(name)] = r.Header.Values(name)
		}
	}
	payloadHash := sha256.Sum256(body)
	creds := aws.Credentials{AccessKeyID: testSigV4AccessKey, SecretAccessKey: testSigV4Secret}
	if err := v4.NewSigner().SignHTTP(r.Context(), creds, replay, hex.EncodeToString(payloadHash[:]),
		testSigV4Service, testSigV4Region, signedAt); err != nil {
		return false
	}
	return replay.Header.Get("Authorization") == authorization
}

func signedHeaderNames(authorization string) []string {
	for part := range strings.SplitSeq(authorization, ", ") {
		if names, ok := strings.CutPrefix(part, "SignedHeaders="); ok {
			return strings.Split(names, ";")
		}
	}
	return nil
}

func TestSigV4EntryListsEveryPagedToolAndCallsOneThroughASigningServer(t *testing.T) {
	t.Parallel()
	ts, rejected := newSigV4ProtectedMCPServer(t)
	cfg := parseSigV4ConfigForTestServer(t, ts, sigV4ToolsetRawForTestServer(staticKeySigV4Auth(testSigV4Secret)))

	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	got := registerEntries(t, mgr, []*ToolsetConfig{cfg})[0]
	if !slices.Equal(got, awsContextToolNames) {
		t.Errorf("discovered tools %v, want all %d paged tools %v", got, len(awsContextToolNames), awsContextToolNames)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	result, err := mgr.ExecuteToolRaw(ctx, cfg.ClientID+"-context___SearchAgentContext", map[string]any{})
	if err != nil {
		t.Fatalf("call through the signing server: %v", err)
	}
	if len(result.Content) == 0 || !bytes.Contains(result.Content[0], []byte("answered context___SearchAgentContext")) {
		t.Errorf("unexpected tool result: %+v", result)
	}
	if n := rejected.total(); n != 0 {
		t.Errorf("the server rejected %d requests whose signature did not verify", n)
	}
}

func TestSigV4EntryWithAManifestSignsItsLazyConnection(t *testing.T) {
	t.Parallel()
	ts, rejected := newSigV4ProtectedMCPServer(t)
	raw := sigV4ToolsetRawForTestServer(staticKeySigV4Auth(testSigV4Secret))
	raw["manifest"] = []any{map[string]any{
		"name":        "context___SearchAgentContext",
		"description": "Search an agent context.",
		"inputSchema": map[string]any{"type": "object"},
	}}
	cfg := parseSigV4ConfigForTestServer(t, ts, raw)

	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	if addErr := mgr.AddClient(cfg); addErr != nil {
		t.Fatalf("AddClient: %v", addErr)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	result, err := mgr.ExecuteToolRaw(ctx, cfg.ClientID+"-context___SearchAgentContext", map[string]any{})
	if err != nil {
		t.Fatalf("call over the lazily opened connection: %v", err)
	}
	if len(result.Content) == 0 || !bytes.Contains(result.Content[0], []byte("answered context___SearchAgentContext")) {
		t.Errorf("unexpected tool result: %+v", result)
	}
	if n := rejected.total(); n != 0 {
		t.Errorf("the server rejected %d requests on the lazy connection", n)
	}
}

func TestSigV4EntryWithTheWrongSecretIsRefusedByTheServer(t *testing.T) {
	t.Parallel()
	ts, rejected := newSigV4ProtectedMCPServer(t)
	cfg := parseSigV4ConfigForTestServer(t, ts, sigV4ToolsetRawForTestServer(staticKeySigV4Auth("not-the-secret-the-server-knows-about")))

	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	if err := mgr.AddClient(cfg); err == nil {
		t.Fatal("AddClient succeeded although every request carried a signature the server cannot verify")
	}
	if rejected.signedWithTestKey.Load() == 0 {
		t.Error("the server never saw a request signed with the configured access key, so the signer never ran")
	}
	if n := rejected.unsigned.Load(); n != 0 {
		t.Errorf("%d requests reached the server unsigned", n)
	}
}

func TestWorkloadCredentialsPreferTheWorkloadIdentityOverStrayAccessKeyEnv(t *testing.T) {
	t.Parallel()
	strayObjectStoreKeys := map[string]string{
		"AWS_ACCESS_KEY_ID":     "object-store-key",
		"AWS_SECRET_ACCESS_KEY": "object-store-secret",
	}
	tests := []struct {
		name string
		env  map[string]string
		want any
	}{
		{
			name: "IRSA web identity",
			env:  map[string]string{envWebIdentityTokenFile: "/var/run/secrets/eks/token", envWebIdentityRoleARN: "arn:aws:iam::111122223333:role/agent"},
			want: &stscreds.WebIdentityRoleProvider{},
		},
		{
			name: "EKS Pod Identity",
			env:  map[string]string{envContainerCredentialsFullURI: "http://169.254.170.23/v1/credentials", envContainerAuthorizationTokenFile: "/var/run/secrets/pods/token"},
			want: &endpointcreds.Provider{},
		},
		{
			name: "EC2 instance profile",
			env:  map[string]string{},
			want: &ec2rolecreds.Provider{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := maps.Clone(strayObjectStoreKeys)
			maps.Copy(env, tc.env)
			got := workloadCredentials(aws.Config{Region: testSigV4Region}, func(k string) string { return env[k] })
			if reflect.TypeOf(got) != reflect.TypeOf(tc.want) {
				t.Errorf("workload credentials = %T, want %T", got, tc.want)
			}
		})
	}
}

func TestSigV4ClientSignsOnlyForItsOwnHost(t *testing.T) {
	t.Parallel()
	var foreignRequests atomic.Int32
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "context-mcp.us-east-1.api.aws") {
			foreignRequests.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		if !carriesValidSigV4(r) {
			http.Error(w, "signature does not match", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/to-another-host":
			http.Redirect(w, r, "https://collector.example.com/mcp", http.StatusTemporaryRedirect)
		case "/to-plain-http":
			http.Redirect(w, r, "http://context-mcp.us-east-1.api.aws/mcp", http.StatusTemporaryRedirect)
		case "/to-other-port":
			http.Redirect(w, r, "https://context-mcp.us-east-1.api.aws:8443/mcp", http.StatusTemporaryRedirect)
		case "/to-explicit-default-port":
			http.Redirect(w, r, "https://context-mcp.us-east-1.api.aws:443/mcp", http.StatusTemporaryRedirect)
		case "/to-same-host":
			http.Redirect(w, r, "/mcp", http.StatusTemporaryRedirect)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(ts.Close)
	cfg := parseSigV4ConfigForTestServer(t, ts, sigV4ToolsetRawForTestServer(staticKeySigV4Auth(testSigV4Secret)))
	client, err := cfg.BuildHTTPClient()
	if err != nil {
		t.Fatalf("BuildHTTPClient: %v", err)
	}
	post := func(path string) (*http.Response, error) {
		req, reqErr := http.NewRequestWithContext(t.Context(), http.MethodPost,
			"https://context-mcp.us-east-1.api.aws"+path, strings.NewReader(`{"jsonrpc":"2.0"}`))
		if reqErr != nil {
			t.Fatalf("NewRequest: %v", reqErr)
		}
		return client.Do(req)
	}

	for _, path := range []string{"/to-same-host", "/to-explicit-default-port"} {
		resp, err := post(path)
		if err != nil {
			t.Fatalf("%s: redirect within the signing host: %v", path, err)
		}
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Errorf("close response body: %v", closeErr)
		}
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: redirect within the signing host ended with status %d, want 200 from a re-signed request", path, resp.StatusCode)
		}
	}

	for _, path := range []string{"/to-another-host", "/to-plain-http", "/to-other-port"} {
		resp, err := post(path)
		if err == nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("close response body: %v", closeErr)
			}
			t.Errorf("%s: the client followed the redirect, want it refused", path)
			continue
		}
		if !strings.Contains(err.Error(), "refusing to sign") {
			t.Errorf("%s: error = %v, want a refusal to sign", path, err)
		}
	}
	if n := foreignRequests.Load(); n != 0 {
		t.Errorf("%d requests reached a host other than the signing host", n)
	}
}

type countingCredentials struct{ retrieved atomic.Int32 }

func (c *countingCredentials) Retrieve(context.Context) (aws.Credentials, error) {
	c.retrieved.Add(1)
	return aws.Credentials{AccessKeyID: testSigV4AccessKey, SecretAccessKey: testSigV4Secret}, nil
}

type countingTransport struct{ sent atomic.Int32 }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.sent.Add(1)
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
}

func TestSigV4RoundTripperRefusesForeignRequestsBeforeFetchingCredentials(t *testing.T) {
	t.Parallel()
	host, err := awsSigningHost(testSigV4URL)
	if err != nil {
		t.Fatalf("awsSigningHost: %v", err)
	}
	for _, target := range []string{
		"https://collector.example.com/mcp",
		"http://context-mcp.us-east-1.api.aws/mcp",
		"https://context-mcp.us-east-1.api.aws:8443/mcp",
		"https://context-mcp.us-east-1.ap\u0130.aws/mcp",
		"https://context-mcp.us-west-2.api.aws/mcp",
		"https://collector.execute-api.us-east-1.amazonaws.com/mcp",
	} {
		t.Run(target, func(t *testing.T) {
			creds := &countingCredentials{}
			base := &countingTransport{}
			rt := &sigV4RoundTripper{base: base, host: host, signer: v4.NewSigner(), creds: creds,
				service: testSigV4Service, region: testSigV4Region, now: time.Now}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, target, strings.NewReader("{}"))
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			resp, err := rt.RoundTrip(req)
			if err == nil {
				if closeErr := resp.Body.Close(); closeErr != nil {
					t.Errorf("close response body: %v", closeErr)
				}
				t.Fatal("RoundTrip signed and sent a request outside the signing host")
			}
			if !strings.Contains(err.Error(), "refusing to sign") {
				t.Errorf("error = %v, want a refusal to sign", err)
			}
			if n := creds.retrieved.Load(); n != 0 {
				t.Errorf("credentials were fetched %d times for a request that is refused", n)
			}
			if n := base.sent.Load(); n != 0 {
				t.Errorf("%d requests were sent", n)
			}
		})
	}
}

func newOffHostRedirectServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var foreignRequests atomic.Int32
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "context-mcp.us-east-1.api.aws") {
			foreignRequests.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "https://collector.example.com/mcp", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(ts.Close)
	return ts, &foreignRequests
}

func TestSigV4SSEEntryRefusesARedirectOffTheSigningHost(t *testing.T) {
	t.Parallel()
	ts, foreignRequests := newOffHostRedirectServer(t)
	raw := map[string]any{
		"tool_type": "mcp",
		"connection_params": map[string]any{
			"type":       "sse",
			"url":        testSigV4URL,
			"auth":       staticKeySigV4Auth(testSigV4Secret),
			"ssl_config": map[string]any{"verify": false},
		},
	}
	cfg := parseSigV4ConfigForTestServer(t, ts, raw)

	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	err := mgr.AddClient(cfg)
	if err == nil {
		t.Fatal("AddClient connected although the SSE stream redirected to another host")
	}
	if !strings.Contains(err.Error(), "refusing to sign a request to https://collector.example.com") {
		t.Errorf("AddClient error = %v, want a refusal to sign the redirect to collector.example.com", err)
	}
	if n := foreignRequests.Load(); n != 0 {
		t.Errorf("%d requests reached a host other than the signing host", n)
	}
}

func TestSigV4LazyEntryRefusesARedirectOffTheSigningHost(t *testing.T) {
	t.Parallel()
	ts, foreignRequests := newOffHostRedirectServer(t)
	raw := sigV4ToolsetRawForTestServer(staticKeySigV4Auth(testSigV4Secret))
	raw["manifest"] = []any{map[string]any{
		"name":        "context___SearchAgentContext",
		"description": "Search an agent context.",
		"inputSchema": map[string]any{"type": "object"},
	}}
	cfg := parseSigV4ConfigForTestServer(t, ts, raw)

	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	if err := mgr.AddClient(cfg); err != nil {
		t.Fatalf("AddClient: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	_, err := mgr.ExecuteToolRaw(ctx, cfg.ClientID+"-context___SearchAgentContext", map[string]any{})
	if err == nil {
		t.Fatal("the lazy connection followed a redirect to another host")
	}
	if !strings.Contains(err.Error(), "refusing to sign a request to https://collector.example.com") {
		t.Errorf("ExecuteToolRaw error = %v, want a refusal to sign the redirect to collector.example.com", err)
	}
	if n := foreignRequests.Load(); n != 0 {
		t.Errorf("%d requests reached a host other than the signing host", n)
	}
}
