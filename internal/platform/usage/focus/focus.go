// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package focus

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/SolaceProducts/solace-agent-mesh/internal/budget"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/pricing"
)

const Version = "1.4"

const effectiveCostCarriesEstimate = false

const serviceProviderIsSolace = true

const spreadsheetFormulaStarts = "=+-@"

const (
	solaceProviderName         = "Solace"
	solaceServiceName          = "Solace Agent Mesh"
	serviceCategory            = "AI and Machine Learning"
	serviceSubcategory         = "Generative AI"
	chargeCategory             = "Usage"
	chargeFrequency            = "Usage-Based"
	pricingCategory            = "Standard"
	billingCurrency            = "USD"
	billingAccountType         = "Agent Mesh"
	consumedUnit               = "Tokens"
	skuMeterSameForEveryBucket = "LLM Tokens"
	recordType                 = "allocation"
	resourceTypeAgent          = "Agent"
	resourceTypeFlow           = "Workflow"
	rootKindWorkflow           = "workflow"
)

var pricingUnit = strconv.Itoa(pricing.TokenQuantity) + " " + consumedUnit

type Account struct {
	ID   string
	Name string
}

type host struct {
	name    string
	service string
}

var hosts = map[string]host{
	"bedrock":          {"AWS", "Amazon Bedrock"},
	"vertex_ai":        {"Google Cloud", "Vertex AI"},
	"azure_openai":     {"Microsoft", "Azure OpenAI"},
	"google_ai_studio": {"Google", "Gemini API"},
	"openai":           {"OpenAI", "OpenAI API"},
	"anthropic":        {"Anthropic", "Claude API"},
}

func hostOf(provider string) host {
	if h, ok := hosts[provider]; ok {
		return h
	}
	return host{name: provider, service: provider}
}

type bucketSpec struct {
	words       string
	direction   string
	cacheAction string
}

var buckets = map[store.SpendBucket]bucketSpec{
	store.SpendBucketUncachedInput: {"input", "Input", ""},
	store.SpendBucketOutput:        {"output", "Output", ""},
	store.SpendBucketCacheRead:     {"cache read", "Input", "Read"},
	store.SpendBucketCacheWrite:    {"cache write", "Input", "Write"},
}

var modelFamilies = []struct{ key, family, developer string }{
	{"claude", "Claude", "Anthropic"},
	{"gpt", "GPT", "OpenAI"},
	{"gemini", "Gemini", "Google"},
	{"gemma", "Gemma", "Google"},
	{"llama", "Llama", "Meta"},
	{"mixtral", "Mixtral", "Mistral AI"},
	{"mistral", "Mistral", "Mistral AI"},
	{"command", "Command", "Cohere"},
	{"nova", "Nova", "Amazon"},
	{"titan", "Titan", "Amazon"},
	{"deepseek", "DeepSeek", "DeepSeek"},
	{"qwen", "Qwen", "Alibaba"},
}

type row struct {
	store.SpendExportRow
	day      time.Time
	account  Account
	complete bool
	host     host
	bucket   bucketSpec
}

type column struct {
	name  string
	value func(r *row) string
}

func null(*row) string { return "" }

func spreadsheetSafe(value func(r *row) string) func(*row) string {
	return func(r *row) string {
		v := value(r)
		if v != "" && strings.ContainsRune(spreadsheetFormulaStarts, rune(v[0])) {
			return "'" + v
		}
		return v
	}
}

func constant(v string) func(*row) string { return func(*row) string { return v } }

var columns = []column{
	{"AllocatedMethodDetails", null},
	{"AllocatedMethodId", null},
	{"AllocatedResourceId", null},
	{"AllocatedResourceName", null},
	{"AllocatedTags", null},
	{"AvailabilityZone", null},
	{"BilledCost", constant(pricing.FormatCost(0))},
	{"BillingAccountId", func(r *row) string { return r.account.ID }},
	{"BillingAccountName", func(r *row) string { return r.account.Name }},
	{"BillingAccountType", constant(billingAccountType)},
	{"BillingCurrency", constant(billingCurrency)},
	{"BillingPeriodEnd", func(r *row) string { return timestamp(budget.PeriodEnd(r.day)) }},
	{"BillingPeriodStart", func(r *row) string { return timestamp(budget.PeriodStart(r.day)) }},
	{"CapacityReservationId", null},
	{"CapacityReservationStatus", null},
	{"ChargeCategory", constant(chargeCategory)},
	{"ChargeClass", null},
	{"ChargeDescription", spreadsheetSafe(chargeDescription)},
	{"ChargeFrequency", constant(chargeFrequency)},
	{"ChargePeriodEnd", func(r *row) string { return timestamp(r.day.AddDate(0, 0, 1)) }},
	{"ChargePeriodStart", func(r *row) string { return timestamp(r.day) }},
	{"CommitmentDiscountCategory", null},
	{"CommitmentDiscountId", null},
	{"CommitmentDiscountName", null},
	{"CommitmentDiscountQuantity", null},
	{"CommitmentDiscountStatus", null},
	{"CommitmentDiscountType", null},
	{"CommitmentDiscountUnit", null},
	{"CommitmentProgramEligibilityDetails", null},
	{"ConsumedQuantity", consumedQuantity},
	{"ConsumedUnit", constant(consumedUnit)},
	{"ContractApplied", null},
	{"ContractedCost", listCost},
	{"ContractedUnitPrice", unitPrice},
	{"EffectiveCost", effectiveCost},
	{"HostProviderName", func(r *row) string { return r.host.name }},
	{"InvoiceDetailId", null},
	{"InvoiceId", null},
	{"InvoiceIssuerName", func(r *row) string { return r.host.name }},
	{"ListCost", listCost},
	{"ListUnitPrice", unitPrice},
	{"PricingCategory", constant(pricingCategory)},
	{"PricingCurrency", constant(billingCurrency)},
	{"PricingCurrencyContractedUnitPrice", unitPrice},
	{"PricingCurrencyEffectiveCost", effectiveCost},
	{"PricingCurrencyListUnitPrice", unitPrice},
	{"PricingQuantity", pricingQuantity},
	{"PricingUnit", constant(pricingUnit)},
	{"RegionId", null},
	{"RegionName", null},
	{"ResourceId", spreadsheetSafe(func(r *row) string { id, _, _ := resource(r); return id })},
	{"ResourceName", spreadsheetSafe(func(r *row) string { _, name, _ := resource(r); return name })},
	{"ResourceType", func(r *row) string { _, _, kind := resource(r); return kind }},
	{"ServiceCategory", constant(serviceCategory)},
	{"ServiceName", serviceName},
	{"ServiceProviderName", serviceProviderName},
	{"ServiceSubcategory", constant(serviceSubcategory)},
	{"SkuId", spreadsheetSafe(skuID)},
	{"SkuMeter", meter},
	{"SkuPriceDetails", skuPriceDetails},
	{"SkuPriceId", spreadsheetSafe(func(r *row) string { return skuID(r) + ":" + string(r.Bucket) })},
	{"SubAccountId", null},
	{"SubAccountName", null},
	{"SubAccountType", null},
	{"Tags", tags},
	{"x_SamRecordType", constant(recordType)},
	{"x_SamCalls", func(r *row) string { return strconv.FormatInt(r.Calls, 10) }},
	{"x_SamPeriodComplete", func(r *row) string { return strconv.FormatBool(r.complete) }},
	{"x_SamUserUnresolved", func(r *row) string { return strconv.FormatBool(!r.UserKnown) }},
	{"x_SamUserId", func(r *row) string { return deref(r.UserID) }},
	{"x_SamAgentId", spreadsheetSafe(func(r *row) string { return idOrName(r.AgentID, r.AgentName) })},
	{"x_SamWorkflowId", spreadsheetSafe(func(r *row) string { return idOrName(r.WorkflowID, r.WorkflowName) })},
	{"x_SamRootId", spreadsheetSafe(func(r *row) string { return idOrName(r.RootID, r.RootName) })},
	{"x_SamEntrypointId", spreadsheetSafe(func(r *row) string { return idOrName(r.EntrypointID, r.EntrypointName) })},
	{"x_SamModelConfigId", func(r *row) string { return deref(r.ModelConfigID) }},
}

func Header() []string {
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = c.name
	}
	return names
}

func listCost(r *row) string { return pricing.FormatCost(r.Cost) }

func effectiveCost(r *row) string {
	if effectiveCostCarriesEstimate {
		return pricing.FormatCost(r.Cost)
	}
	return pricing.FormatCost(0)
}

func unitPrice(r *row) string {
	return pricing.FormatCost(r.Rate * pow10(pricing.CostDecimalPlaces-pricing.DecimalPlaces))
}

func consumedQuantity(r *row) string { return wholeNumberTypedAsDecimal(r.Tokens) }

func wholeNumberTypedAsDecimal(n int64) string { return strconv.FormatInt(n, 10) + ".0" }

func pricingQuantity(r *row) string {
	places := len(strconv.Itoa(pricing.TokenQuantity)) - 1
	return fmt.Sprintf("%d.%0*d", r.Tokens/pricing.TokenQuantity, places, r.Tokens%pricing.TokenQuantity)
}

func serviceProviderName(r *row) string {
	if serviceProviderIsSolace {
		return solaceProviderName
	}
	return r.host.name
}

func serviceName(r *row) string {
	if serviceProviderIsSolace {
		return solaceServiceName
	}
	return r.host.service
}

func resource(r *row) (id, name, kind string) {
	if r.AgentID != nil || r.AgentName != nil {
		return idOrName(r.AgentID, r.AgentName), deref(r.AgentLabel), resourceTypeAgent
	}
	if r.WorkflowID != nil || r.WorkflowName != nil {
		return idOrName(r.WorkflowID, r.WorkflowName), deref(r.WorkflowLabel), resourceTypeFlow
	}
	if deref(r.RootKind) == rootKindWorkflow {
		return idOrName(r.RootID, r.RootName), deref(r.RootLabel), resourceTypeFlow
	}
	return "", "", ""
}

func chargeDescription(r *row) string {
	return cmp.Or(deref(r.ModelLabel), r.ServedModel) + " " + r.bucket.words + " tokens"
}

func skuID(r *row) string { return idOrName(r.ModelConfigID, r.ModelName) }

func meter(r *row) string {
	if skuID(r) == "" {
		return ""
	}
	return skuMeterSameForEveryBucket
}

func skuPriceDetails(r *row) string {
	details := map[string]string{"TokenDirection": r.bucket.direction, "ModelId": r.ServedModel}
	if r.bucket.cacheAction != "" {
		details["TokenCacheAction"] = r.bucket.cacheAction
	}
	if family, developer, ok := modelFamily(r.ServedModel); ok {
		details["ModelFamily"] = family
		details["ModelDeveloper"] = developer
	}
	return jsonObject(details)
}

func modelFamily(servedModel string) (family, developer string, ok bool) {
	words := strings.FieldsFunc(strings.ToLower(servedModel), func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.IsDigit(c)
	})
	for _, word := range words {
		for _, m := range modelFamilies {
			if namesFamily(word, m.key) {
				return m.family, m.developer, true
			}
		}
	}
	return "", "", false
}

func namesFamily(word, key string) bool {
	version, ok := strings.CutPrefix(word, key)
	return ok && (version == "" || unicode.IsDigit(rune(version[0])))
}

func tags(r *row) string {
	t := map[string]string{"sam/user": ""}
	if r.UserKnown {
		t["sam/user"] = deref(r.UserID)
	}
	for key, label := range map[string]*string{
		"sam/agent":      r.AgentLabel,
		"sam/workflow":   r.WorkflowLabel,
		"sam/root":       r.RootLabel,
		"sam/entrypoint": r.EntrypointLabel,
		"sam/model":      r.ModelLabel,
	} {
		if v := deref(label); v != "" {
			t[key] = v
		}
	}
	return jsonObject(t)
}

func jsonObject(m map[string]string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		panic(fmt.Sprintf("focus: encode a string map: %v", err))
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func timestamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func idOrName(id, name *string) string {
	if id != nil {
		return *id
	}
	return deref(name)
}

func pow10(n int) int64 {
	v := int64(1)
	for range n {
		v *= 10
	}
	return v
}
