// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const (
	mcpSubtypeAWSContext      = "aws_context"
	awsContextSigningService  = "context-mcp"
	awsContextAgentContextArg = "agentContextId"
	awsContextDefaultRegion   = "us-east-1"
	awsContextAuthAccessKey   = "access_key"
	awsContextAuthSignIn      = "aws_sign_in"

	awsContextAuthWorkloadIdentity = "workload_identity"
)

var awsContextReadTools = []string{
	"context___SearchAgentContext",
	"context___TraverseAgentContext",
	"context___AgenticRetrieve",
	"context___GetAgentContext",
}

const awsContextExternalIDField = "external_id"

var awsContextRoleFields = []string{"role_arn", awsContextExternalIDField, "session_name"}

func dropStoredExternalIDUnderSignIn(merged map[string]any, requested any, sent bool) {
	if trimmedValue(merged, "auth_type") != awsContextAuthSignIn {
		return
	}
	if value, isString := requested.(string); sent && isString && strings.TrimSpace(value) != "" && value != redactedSentinel {
		return
	}
	delete(merged, awsContextExternalIDField)
}

//go:embed connector_aws_context_tools.json
var awsContextReadToolsJSON []byte

func awsContextReadToolManifest() []any {
	var entries []any
	if err := json.Unmarshal(awsContextReadToolsJSON, &entries); err != nil {
		panic(fmt.Sprintf("embedded AWS Context tool manifest: %v", err))
	}
	return entries
}

func awsContextDescribeManifest(values map[string]any) []any {
	names := splitMCPNameList(values["allow_list"])
	if len(names) == 0 {
		names = awsContextReadTools
	}
	known := make(map[string]map[string]any)
	for _, raw := range awsContextReadToolManifest() {
		if entry, ok := raw.(map[string]any); ok {
			if name, _ := entry["name"].(string); name != "" {
				known[name] = entry
			}
		}
	}
	out := make([]any, 0, len(names))
	for _, name := range names {
		entry, ok := known[name]
		if !ok {
			out = append(out, map[string]any{"name": name})
			continue
		}
		out = append(out, withoutAgentContextArgument(entry))
	}
	return out
}

func awsContextSchemaUnknown(conn *store.Connector, toolName string) bool {
	return isAWSContextConnector(conn.Type, derefStr(conn.Subtype)) && !slices.Contains(awsContextReadTools, toolName)
}

func withoutAgentContextArgument(entry map[string]any) map[string]any {
	schema, _ := entry["inputSchema"].(map[string]any)
	stripped := maps.Clone(schema)
	if props, ok := schema["properties"].(map[string]any); ok {
		kept := maps.Clone(props)
		delete(kept, awsContextAgentContextArg)
		stripped["properties"] = kept
	}
	if required, ok := schema["required"].([]any); ok {
		stripped["required"] = slices.DeleteFunc(slices.Clone(required), func(v any) bool { return v == awsContextAgentContextArg })
	}
	out := maps.Clone(entry)
	out["inputSchema"] = stripped
	return out
}

func isAWSContextConnector(connType, subtype string) bool {
	return connType == "mcp" && subtype == mcpSubtypeAWSContext
}

func awsContextMCPServerURL(region string) string {
	return "https://context-mcp." + region + ".api.aws/mcp"
}

var awsRegionPattern = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-\d+$`)

func buildAWSContextConnectorTool(conn ConnectorConfig, connUUID string) map[string]any {
	region := cmp.Or(trimmedValue(conn.Values, "region"), awsContextDefaultRegion)
	params := map[string]any{"type": "streamable-http"}
	result := map[string]any{
		"tool_type":         "mcp",
		"connection_params": params,
		"fixed_arguments": map[string]any{
			awsContextAgentContextArg: trimmedValue(conn.Values, "agent_context_id"),
		},
	}
	if !awsRegionPattern.MatchString(region) {
		return result
	}
	params["url"] = awsContextMCPServerURL(region)
	mergeMCPFilterAndManifest(result, conn.Values)
	switch trimmedValue(conn.Values, "auth_type") {
	case awsContextAuthSignIn:
		result["auth"] = map[string]any{"type": "oauth2"}
		result["manifest"] = awsContextReadToolManifest()
	case awsContextAuthAccessKey, awsContextAuthWorkloadIdentity:
		params["auth"] = awsContextSigV4Auth(conn.Values, connUUID, region)
	}
	if result["allow_list"] == nil && result["deny_list"] == nil && result["tool_name"] == nil {
		result["allow_list"] = slices.Clone(awsContextReadTools)
	}
	return result
}

func awsContextSigV4Auth(values map[string]any, connUUID, region string) map[string]any {
	auth := map[string]any{
		"type":    "aws_sigv4",
		"service": awsContextSigningService,
		"region":  region,
	}
	if trimmedValue(values, "auth_type") == awsContextAuthAccessKey {
		auth["aws_access_key_id"] = stringOrEnvVar(values, "aws_access_key_id", "AWS_ACCESS_KEY_ID_"+connUUID)
		auth["aws_secret_access_key"] = stringOrEnvVar(values, "aws_secret_access_key", "AWS_SECRET_ACCESS_KEY_"+connUUID)
	}
	if roleARN := trimmedValue(values, "role_arn"); roleARN != "" {
		auth["role_arn"] = roleARN
		if trimmedValue(values, "external_id") != "" {
			auth["external_id"] = stringOrEnvVar(values, "external_id", "EXTERNAL_ID_"+connUUID)
		}
		if sessionName := trimmedValue(values, "session_name"); sessionName != "" {
			auth["session_name"] = sessionName
		}
	}
	return auth
}

func trimmedValue(values map[string]any, key string) string {
	s, _ := values[key].(string)
	return strings.TrimSpace(s)
}

func validateAWSContextValues(values map[string]any) error {
	if trimmedValue(values, "agent_context_id") == "" {
		return &ValidationError{
			Message: "Missing agent context ID. Enter the ID of the agent context, which starts with ac-.",
			Field:   "agent_context_id",
		}
	}
	if trimmedValue(values, "auth_type") == "" {
		return &ValidationError{
			Message: "Missing AWS credentials. Choose workload identity, an AWS access key, or sign in with AWS.",
			Field:   "auth_type",
		}
	}
	if err := refuseRemoteOnlyMCPValues(values); err != nil {
		return err
	}
	if trimmedValue(values, "auth_type") == awsContextAuthSignIn {
		return validateAWSContextSignInValues(values)
	}
	keyID := trimmedValue(values, "aws_access_key_id")
	secret := trimmedValue(values, "aws_secret_access_key")
	if trimmedValue(values, "auth_type") == awsContextAuthAccessKey && keyID == "" && secret == "" {
		return &ValidationError{
			Message: "Missing AWS access key. Enter the AWS access key ID and the AWS secret access key.",
			Field:   "aws_access_key_id",
		}
	}
	if trimmedValue(values, "auth_type") == awsContextAuthAccessKey && (keyID == "") != (secret == "") {
		return &ValidationError{
			Message: "Incomplete access key. Enter both the AWS access key ID and the AWS secret access key.",
			Field:   "aws_secret_access_key",
		}
	}
	if trimmedValue(values, "role_arn") == "" {
		for _, field := range []string{"external_id", "session_name"} {
			if trimmedValue(values, field) != "" {
				return &ValidationError{
					Message: "Missing role ARN. Enter a role ARN, or clear External ID and Session name.",
					Field:   field,
				}
			}
		}
	}
	return nil
}

var remoteOnlyMCPValueKeys = []string{"ssl_config", "selected_tools"}

func refuseRemoteOnlyMCPValues(values map[string]any) error {
	for _, key := range remoteOnlyMCPValueKeys {
		if isEmptyConnectorValue(values[key]) {
			continue
		}
		return &ValidationError{
			Message: fmt.Sprintf("%s doesn't apply to an AWS Context connector. Agent Mesh sets the server and its tools; remove %s.", key, key),
			Field:   key,
		}
	}
	return nil
}

func isEmptyConnectorValue(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case map[string]any:
		return len(v) == 0
	case []any:
		return len(v) == 0
	default:
		return false
	}
}

func validateAWSContextSignInValues(values map[string]any) error {
	for _, field := range awsContextRoleFields {
		if trimmedValue(values, field) != "" {
			return &ValidationError{
				Message: "Role settings don't apply when users sign in with AWS. Clear Role ARN, External ID and Session name.",
				Field:   field,
			}
		}
	}
	for _, name := range splitMCPNameList(values["allow_list"]) {
		if !slices.Contains(awsContextReadTools, name) {
			return &ValidationError{
				Message: fmt.Sprintf("Unavailable tool %s. When users sign in with AWS, the allow list can name only %s.", name, strings.Join(awsContextReadTools, ", ")),
				Field:   "allow_list",
			}
		}
	}
	return nil
}
