// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mcp

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/ec2rolecreds"
	"github.com/aws/aws-sdk-go-v2/credentials/endpointcreds"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/SolaceProducts/solace-agent-mesh/internal/awsretry"
)

const (
	AuthTypeAWSSigV4 = "aws_sigv4"

	defaultAWSRoleSessionName = "solace-agent-mesh-mcp"

	assumedRoleRenewBeforeExpiry = 5 * time.Minute
)

var awsSigningHostSuffixes = []string{".api.aws", ".amazonaws.com", ".amazonaws.com.cn"}

func awsSigningHost(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("mcp connection_params.auth type %s needs a valid https url", AuthTypeAWSSigV4)
	}
	if u.Scheme != "https" {
		return "", fmt.Errorf("mcp connection_params.auth type %s needs an https url, not %s", AuthTypeAWSSigV4, u.Scheme)
	}
	host, ascii := normalizedHostname(u)
	if !ascii {
		return "", fmt.Errorf("mcp connection_params.auth type %s needs an ASCII host; write an internationalized host in its xn-- form",
			AuthTypeAWSSigV4)
	}
	if !slices.ContainsFunc(awsSigningHostSuffixes, func(suffix string) bool { return strings.HasSuffix(host, suffix) }) {
		return "", fmt.Errorf("mcp connection_params.auth type %s signs only for AWS endpoints; %s does not end in %s",
			AuthTypeAWSSigV4, host, strings.Join(awsSigningHostSuffixes, ", "))
	}
	key, _ := signingHostKey(u)
	return key, nil
}

func normalizedHostname(u *url.URL) (string, bool) {
	host := strings.TrimSuffix(u.Hostname(), ".")
	for i := range len(host) {
		if host[i] >= utf8.RuneSelf {
			return "", false
		}
	}
	return strings.ToLower(host), true
}

func signingHostKey(u *url.URL) (string, bool) {
	host, ascii := normalizedHostname(u)
	if !ascii {
		return "", false
	}
	return net.JoinHostPort(host, cmp.Or(u.Port(), "443")), true
}

type AWSSigV4Config struct {
	Service         string
	Region          string
	AccessKeyID     string
	SecretAccessKey string
	RoleARN         string
	ExternalID      string
	SessionName     string
}

func parseAWSSigV4Auth(raw map[string]any) (*AWSSigV4Config, error) {
	sig := &AWSSigV4Config{
		Service:         trimmedString(raw, "service"),
		Region:          trimmedString(raw, "region"),
		AccessKeyID:     trimmedString(raw, "aws_access_key_id"),
		SecretAccessKey: trimmedString(raw, "aws_secret_access_key"),
		RoleARN:         trimmedString(raw, "role_arn"),
		ExternalID:      trimmedString(raw, "external_id"),
		SessionName:     trimmedString(raw, "session_name"),
	}
	var missing []string
	if sig.Service == "" {
		missing = append(missing, "service")
	}
	if sig.Region == "" {
		missing = append(missing, "region")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("mcp connection_params.auth type %s missing required %s",
			AuthTypeAWSSigV4, strings.Join(missing, " and "))
	}
	if (sig.AccessKeyID == "") != (sig.SecretAccessKey == "") {
		return nil, fmt.Errorf("mcp connection_params.auth type %s: aws_access_key_id and aws_secret_access_key must be set together",
			AuthTypeAWSSigV4)
	}
	if sig.AccessKeyID == "" && declaresAccessKey(raw) {
		return nil, fmt.Errorf("mcp connection_params.auth type %s: aws_access_key_id and aws_secret_access_key are present but empty; set their values (check that their environment variables are set) or remove both keys to sign with the workload identity",
			AuthTypeAWSSigV4)
	}
	if sig.RoleARN == "" && (sig.ExternalID != "" || sig.SessionName != "") {
		return nil, fmt.Errorf("mcp connection_params.auth type %s: external_id and session_name need role_arn",
			AuthTypeAWSSigV4)
	}
	return sig, nil
}

func declaresAccessKey(raw map[string]any) bool {
	_, hasID := raw["aws_access_key_id"]
	_, hasSecret := raw["aws_secret_access_key"]
	return hasID || hasSecret
}

func trimmedString(raw map[string]any, key string) string {
	s, _ := raw[key].(string)
	return strings.TrimSpace(s)
}

func (sig *AWSSigV4Config) credentialsProvider(getenv func(string) string) aws.CredentialsProvider {
	stsConfig := awsretry.Apply(aws.Config{Region: sig.Region})
	base := sig.baseCredentials(stsConfig, getenv)
	if sig.RoleARN == "" {
		return base
	}
	stsConfig.Credentials = base
	assumeRole := stscreds.NewAssumeRoleProvider(sts.NewFromConfig(stsConfig), sig.RoleARN, func(o *stscreds.AssumeRoleOptions) {
		o.RoleSessionName = cmp.Or(sig.SessionName, defaultAWSRoleSessionName)
		if sig.ExternalID != "" {
			o.ExternalID = aws.String(sig.ExternalID)
		}
	})
	return renewedBeforeExpiry(assumeRole)
}

func (sig *AWSSigV4Config) baseCredentials(stsConfig aws.Config, getenv func(string) string) aws.CredentialsProvider {
	if sig.AccessKeyID != "" {
		return credentials.NewStaticCredentialsProvider(sig.AccessKeyID, sig.SecretAccessKey, "")
	}
	return renewedBeforeExpiry(workloadCredentials(stsConfig, getenv))
}

func renewedBeforeExpiry(provider aws.CredentialsProvider) aws.CredentialsProvider {
	return aws.NewCredentialsCache(provider, func(o *aws.CredentialsCacheOptions) {
		o.ExpiryWindow = assumedRoleRenewBeforeExpiry
	})
}

const (
	envWebIdentityTokenFile            = "AWS_WEB_IDENTITY_TOKEN_FILE"
	envWebIdentityRoleARN              = "AWS_ROLE_ARN"
	envWebIdentityRoleSessionName      = "AWS_ROLE_SESSION_NAME"
	envContainerCredentialsFullURI     = "AWS_CONTAINER_CREDENTIALS_FULL_URI"
	envContainerAuthorizationTokenFile = "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE"
	envContainerAuthorizationToken     = "AWS_CONTAINER_AUTHORIZATION_TOKEN"
)

func workloadCredentials(stsConfig aws.Config, getenv func(string) string) aws.CredentialsProvider {
	if tokenFile := getenv(envWebIdentityTokenFile); tokenFile != "" {
		return stscreds.NewWebIdentityRoleProvider(sts.NewFromConfig(stsConfig), getenv(envWebIdentityRoleARN),
			stscreds.IdentityTokenFile(tokenFile), func(o *stscreds.WebIdentityRoleOptions) {
				o.RoleSessionName = cmp.Or(getenv(envWebIdentityRoleSessionName), defaultAWSRoleSessionName)
			})
	}
	if endpoint := getenv(envContainerCredentialsFullURI); endpoint != "" {
		return endpointcreds.New(endpoint, func(o *endpointcreds.Options) {
			o.AuthorizationTokenProvider = containerAuthorizationToken(getenv)
		})
	}
	return ec2rolecreds.New()
}

func containerAuthorizationToken(getenv func(string) string) endpointcreds.AuthTokenProvider {
	if tokenFile := getenv(envContainerAuthorizationTokenFile); tokenFile != "" {
		return endpointcreds.TokenProviderFunc(func() (string, error) {
			token, err := os.ReadFile(tokenFile)
			if err != nil {
				return "", fmt.Errorf("read container authorization token: %w", err)
			}
			return strings.TrimSpace(string(token)), nil
		})
	}
	if token := getenv(envContainerAuthorizationToken); token != "" {
		return endpointcreds.TokenProviderFunc(func() (string, error) { return token, nil })
	}
	return nil
}

func (sig *AWSSigV4Config) signingTransport(base http.RoundTripper, host string) http.RoundTripper {
	return &sigV4RoundTripper{
		base:    base,
		host:    host,
		signer:  v4.NewSigner(),
		creds:   sig.credentialsProvider(os.Getenv),
		service: sig.Service,
		region:  sig.Region,
		now:     time.Now,
	}
}

type sigV4RoundTripper struct {
	base    http.RoundTripper
	host    string
	signer  *v4.Signer
	creds   aws.CredentialsProvider
	service string
	region  string
	now     func() time.Time
}

func (t *sigV4RoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := drainRequestBody(req)
	if err != nil {
		return nil, fmt.Errorf("sign AWS request: read body: %w", err)
	}
	if key, ok := signingHostKey(req.URL); !ok || req.URL.Scheme != "https" || key != t.host {
		return nil, fmt.Errorf("sign AWS request: refusing to sign a request to %s://%s; this entry signs only for https://%s",
			req.URL.Scheme, req.URL.Host, t.host)
	}
	creds, err := t.creds.Retrieve(req.Context())
	if err != nil {
		return nil, fmt.Errorf("sign AWS request: retrieve credentials: %w", err)
	}
	signed := withReplayableBody(req, body)
	payloadHash := sha256.Sum256(body)
	if err := t.signer.SignHTTP(req.Context(), creds, signed, hex.EncodeToString(payloadHash[:]),
		t.service, t.region, t.now()); err != nil {
		return nil, fmt.Errorf("sign AWS request: %w", err)
	}
	return t.base.RoundTrip(signed)
}

func drainRequestBody(req *http.Request) ([]byte, error) {
	if req.Body == nil || req.Body == http.NoBody {
		return nil, nil
	}
	body, readErr := io.ReadAll(req.Body)
	closeErr := req.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	return body, closeErr
}

func withReplayableBody(req *http.Request, body []byte) *http.Request {
	clone := req.Clone(req.Context())
	if req.Body == nil || req.Body == http.NoBody {
		return clone
	}
	clone.Body = io.NopCloser(bytes.NewReader(body))
	clone.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	clone.ContentLength = int64(len(body))
	return clone
}
