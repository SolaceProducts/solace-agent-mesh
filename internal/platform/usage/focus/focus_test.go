// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package focus

import (
	"bytes"
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"golang.org/x/text/currency"
)

const (
	specColumnsFile   = "testdata/focus-1.4-cost-and-usage-columns.csv"
	specColumnsSource = "model-1.4.json in the v1.4 release of github.com/FinOps-Open-Cost-and-Usage-Spec/FOCUS_Spec, copied by hand"
)

var nullableMandatory = []string{"ChargeClass"}

var conditionalForUsage = []string{
	"BillingAccountType", "ConsumedQuantity", "ConsumedUnit", "ContractedUnitPrice", "ListUnitPrice",
	"PricingCategory", "PricingCurrency", "PricingCurrencyContractedUnitPrice",
	"PricingCurrencyEffectiveCost", "PricingCurrencyListUnitPrice",
	"SkuId", "SkuMeter", "SkuPriceId", "SkuPriceDetails", "Tags",
}

var (
	testDay     = time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	testAccount = Account{ID: "mesh-1", Name: "Production mesh"}
)

type specColumn struct {
	name, level, format string
	allowed             []string
}

func readSpecColumns(t *testing.T) []specColumn {
	t.Helper()
	f, err := os.Open(specColumnsFile)
	if err != nil {
		t.Fatalf("open spec columns taken from %s: %v", specColumnsSource, err)
	}
	defer func() { _ = f.Close() }()
	records, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("read spec columns: %v", err)
	}
	out := make([]specColumn, 0, len(records)-1)
	for _, r := range records[1:] {
		c := specColumn{name: r[0], level: r[1], format: r[2]}
		if r[3] != "" {
			c.allowed = strings.Split(r[3], "|")
		}
		out = append(out, c)
	}
	return out
}

var (
	focusDecimal  = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?(E-?[0-9]+)?$`)
	focusDateTime = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)
	focusCurrency = regexp.MustCompile(`^[A-Z]{3}$`)
	focusUnit     = regexp.MustCompile(`^([1-9][0-9]* )?[A-Za-z]+([-/]([1-9][0-9]* )?[A-Za-z]+)*$`)
)

var focusFormats = map[string]func(string) error{
	"string": func(string) error { return nil },
	"decimal": func(s string) error {
		return matches(focusDecimal, s, "a plain or E-notation number with no sign but a leading minus")
	},
	"datetime": func(s string) error {
		if err := matches(focusDateTime, s, "YYYY-MM-DDTHH:mm:ssZ"); err != nil {
			return err
		}
		_, err := time.Parse(time.RFC3339, s)
		return err
	},
	"currency": func(s string) error {
		if err := matches(focusCurrency, s, "a three-letter upper-case code"); err != nil {
			return err
		}
		_, err := currency.ParseISO(s)
		return err
	},
	"unit": func(s string) error {
		return matches(focusUnit, s, "an optional whole quantity and base units joined by - or /")
	},
	"keyvalue": func(s string) error { return jsonObjectCell(s, true) },
	"json":     func(s string) error { return jsonObjectCell(s, false) },
}

func matches(re *regexp.Regexp, s, want string) error {
	if !re.MatchString(s) {
		return fmt.Errorf("want %s", want)
	}
	return nil
}

func jsonObjectCell(s string, scalarsOnly bool) error {
	dec := json.NewDecoder(strings.NewReader(s))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return fmt.Errorf("not a JSON object")
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key := tok.(string)
		if seen[key] {
			return fmt.Errorf("key %q repeats", key)
		}
		seen[key] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return err
		}
		if scalarsOnly && (value[0] == '{' || value[0] == '[') {
			return fmt.Errorf("key %q holds an object or array", key)
		}
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("text after the object")
	}
	return nil
}

func exportRow(edit func(*store.SpendExportRow)) store.SpendExportRow {
	r := store.SpendExportRow{
		UserID:          new("7f3a0000-0000-0000-0000-000000000001"),
		UserKnown:       true,
		AgentID:         new("a0000000-0000-0000-0000-000000000001"),
		AgentLabel:      new("research-agent"),
		EntrypointName:  new("web-ui"),
		EntrypointLabel: new("web-ui"),
		ModelConfigID:   new("c0000000-0000-0000-0000-000000000001"),
		ModelLabel:      new("sonnet"),
		ServedModel:     "anthropic.claude-sonnet-4-5",
		Host:            "bedrock",
		Bucket:          store.SpendBucketUncachedInput,
		Rate:            30_000,
		Calls:           12,
		Tokens:          1_840_000,
		Cost:            30_000 * 1_840_000,
	}
	if edit != nil {
		edit(&r)
	}
	return r
}

func writeFile(t *testing.T, now time.Time, day time.Time, rows ...store.SpendExportRow) [][]string {
	t.Helper()
	var buf bytes.Buffer
	w, err := NewWriter(&buf, testAccount, now)
	if err != nil {
		t.Fatalf("new writer: %v", err)
	}
	if err := w.WriteDay(day.UnixMilli(), rows); err != nil {
		t.Fatalf("write day: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if w.Rows() != int64(len(rows)) {
		t.Errorf("Rows() = %d, want %d", w.Rows(), len(rows))
	}
	return readFile(t, buf.Bytes())
}

func readFile(t *testing.T, file []byte) [][]string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	plain, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("decompress: %v", err)
	}
	records, err := csv.NewReader(bytes.NewReader(plain)).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	return records
}

func byName(header, record []string) map[string]string {
	m := make(map[string]string, len(header))
	for i, name := range header {
		m[name] = record[i]
	}
	return m
}

func everyBucket() []store.SpendExportRow {
	return []store.SpendExportRow{
		exportRow(nil),
		exportRow(func(r *store.SpendExportRow) {
			r.Bucket, r.Rate, r.Tokens, r.Cost = store.SpendBucketOutput, 150_000, 212_000, 150_000*212_000
		}),
		exportRow(func(r *store.SpendExportRow) {
			r.Bucket, r.Rate, r.Tokens, r.Cost = store.SpendBucketCacheRead, 3, 7, 21
		}),
		exportRow(func(r *store.SpendExportRow) {
			r.Bucket, r.Rate, r.Tokens, r.Cost = store.SpendBucketCacheWrite, 0, 5, 0
			r.AgentID, r.AgentLabel, r.RootKind, r.RootName, r.RootLabel = nil, nil, new("workflow"), new("triage"), new("triage")
			r.UserID, r.UserSub, r.UserKnown = nil, new("someone@example.com"), false
			r.Host, r.ServedModel = "ollama", "local-model"
		}),
	}
}

func TestHeaderHasEveryFocusColumnThenOnlyExtensions(t *testing.T) {
	header := Header()
	spec := readSpecColumns(t)
	for _, c := range spec {
		if n := countOf(header, c.name); n != 1 {
			t.Errorf("FOCUS %s column %s appears %d times in the header, want once", c.level, c.name, n)
		}
	}
	for _, name := range header {
		inSpec := slices.ContainsFunc(spec, func(c specColumn) bool { return c.name == name })
		if !inSpec && !strings.HasPrefix(name, "x_") {
			t.Errorf("column %s is neither a FOCUS 1.4 column nor prefixed x_", name)
		}
	}
}

func countOf(s []string, v string) int {
	n := 0
	for _, x := range s {
		if x == v {
			n++
		}
	}
	return n
}

func TestEveryRowFillsTheColumnsFocusRequiresOfAUsageRow(t *testing.T) {
	records := writeFile(t, testDay.AddDate(0, 0, 2), testDay, everyBucket()...)
	header := records[0]
	required := slices.Clone(conditionalForUsage)
	for _, c := range readSpecColumns(t) {
		if c.level == "Mandatory" && !slices.Contains(nullableMandatory, c.name) {
			required = append(required, c.name)
		}
	}
	for i, record := range records[1:] {
		if len(record) != len(header) {
			t.Fatalf("row %d has %d cells, header has %d", i, len(record), len(header))
		}
		values := byName(header, record)
		for _, name := range required {
			if values[name] == "" {
				t.Errorf("row %d: required column %s is null", i, name)
			}
		}
	}
}

func TestEveryValueHasItsFocusColumnsFormatAndAnAllowedValue(t *testing.T) {
	records := writeFile(t, testDay.AddDate(0, 0, 2), testDay, everyBucket()...)
	header := records[0]
	for _, c := range readSpecColumns(t) {
		col := slices.Index(header, c.name)
		if col < 0 {
			t.Fatalf("FOCUS column %s is not in the header", c.name)
		}
		for i, record := range records[1:] {
			cell := record[col]
			if cell == "" {
				continue
			}
			if err := focusFormats[c.format](cell); err != nil {
				t.Errorf("row %d: %s %q is not FOCUS %s format: %v", i, c.name, cell, c.format, err)
			}
			if len(c.allowed) > 0 && !slices.Contains(c.allowed, cell) {
				t.Errorf("row %d: %s %q is not one of the values FOCUS allows: %v", i, c.name, cell, c.allowed)
			}
		}
	}
}

func TestEveryRowCostsItsUnitPriceTimesItsPricingQuantity(t *testing.T) {
	records := writeFile(t, testDay.AddDate(0, 0, 2), testDay, everyBucket()...)
	header := records[0]
	for i, record := range records[1:] {
		v := byName(header, record)
		quantity := decimal(t, v["PricingQuantity"])
		for _, pair := range [][2]string{{"ListUnitPrice", "ListCost"}, {"ContractedUnitPrice", "ContractedCost"}} {
			product := new(big.Rat).Mul(decimal(t, v[pair[0]]), quantity)
			if product.Cmp(decimal(t, v[pair[1]])) != 0 {
				t.Errorf("row %d: %s %s × PricingQuantity %s = %s, but %s is %s",
					i, pair[0], v[pair[0]], v["PricingQuantity"], product.FloatString(12), pair[1], v[pair[1]])
			}
		}
		consumed := decimal(t, v["ConsumedQuantity"])
		if new(big.Rat).Mul(quantity, big.NewRat(1_000_000, 1)).Cmp(consumed) != 0 {
			t.Errorf("row %d: PricingQuantity %s is not ConsumedQuantity %s in millions", i, v["PricingQuantity"], v["ConsumedQuantity"])
		}
	}
}

func decimal(t *testing.T, s string) *big.Rat {
	t.Helper()
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		t.Fatalf("%q is not a decimal", s)
	}
	return r
}

func TestARowIsAnAllocationOfTheHostsCharge(t *testing.T) {
	records := writeFile(t, testDay.AddDate(0, 0, 2), testDay, exportRow(nil))
	v := byName(records[0], records[1])
	want := map[string]string{
		"BilledCost":                         "0.0000000000",
		"EffectiveCost":                      "0.0000000000",
		"ListCost":                           "5.5200000000",
		"ContractedCost":                     "5.5200000000",
		"ListUnitPrice":                      "3.0000000000",
		"PricingQuantity":                    "1.840000",
		"PricingUnit":                        "1000000 Tokens",
		"ConsumedQuantity":                   "1840000.0",
		"ConsumedUnit":                       "Tokens",
		"ServiceProviderName":                "Solace",
		"ServiceName":                        "Solace Agent Mesh",
		"HostProviderName":                   "AWS",
		"InvoiceIssuerName":                  "AWS",
		"ServiceCategory":                    "AI and Machine Learning",
		"ServiceSubcategory":                 "Generative AI",
		"ChargeCategory":                     "Usage",
		"ChargeClass":                        "",
		"ChargeFrequency":                    "Usage-Based",
		"ChargeDescription":                  "sonnet input tokens",
		"ChargePeriodStart":                  "2026-10-31T00:00:00Z",
		"ChargePeriodEnd":                    "2026-11-01T00:00:00Z",
		"BillingPeriodStart":                 "2026-10-01T00:00:00Z",
		"BillingPeriodEnd":                   "2026-11-01T00:00:00Z",
		"BillingAccountId":                   "mesh-1",
		"BillingAccountName":                 "Production mesh",
		"BillingCurrency":                    "USD",
		"BillingAccountType":                 "Agent Mesh",
		"PricingCurrency":                    "USD",
		"PricingCurrencyListUnitPrice":       "3.0000000000",
		"PricingCurrencyContractedUnitPrice": "3.0000000000",
		"PricingCurrencyEffectiveCost":       "0.0000000000",
		"SkuMeter":                           "LLM Tokens",
		"ResourceId":                         "a0000000-0000-0000-0000-000000000001",
		"ResourceName":                       "research-agent",
		"ResourceType":                       "Agent",
		"SkuId":                              "c0000000-0000-0000-0000-000000000001",
		"SkuPriceId":                         "c0000000-0000-0000-0000-000000000001:input",
		"SkuPriceDetails":                    `{"ModelDeveloper":"Anthropic","ModelFamily":"Claude","ModelId":"anthropic.claude-sonnet-4-5","TokenDirection":"Input"}`,
		"Tags":                               `{"sam/agent":"research-agent","sam/entrypoint":"web-ui","sam/model":"sonnet","sam/user":"7f3a0000-0000-0000-0000-000000000001"}`,
		"x_SamRecordType":                    "allocation",
		"x_SamCalls":                         "12",
		"x_SamPeriodComplete":                "true",
		"x_SamUserUnresolved":                "false",
		"x_SamUserId":                        "7f3a0000-0000-0000-0000-000000000001",
		"x_SamAgentId":                       "a0000000-0000-0000-0000-000000000001",
		"x_SamEntrypointId":                  "web-ui",
		"x_SamModelConfigId":                 "c0000000-0000-0000-0000-000000000001",
	}
	for name, w := range want {
		if v[name] != w {
			t.Errorf("%s = %q, want %q", name, v[name], w)
		}
	}
}

func TestAnUnresolvedUserIsNeverNamed(t *testing.T) {
	records := writeFile(t, testDay.AddDate(0, 0, 2), testDay, everyBucket()[3])
	v := byName(records[0], records[1])
	if strings.Contains(strings.Join(records[1], ","), "someone@example.com") {
		t.Errorf("the identity name of a user with no users row is in the file: %v", records[1])
	}
	var tags map[string]string
	if err := json.Unmarshal([]byte(v["Tags"]), &tags); err != nil {
		t.Fatalf("Tags is not a JSON object: %v", err)
	}
	if user, ok := tags["sam/user"]; !ok || user != "" || v["x_SamUserUnresolved"] != "true" || v["x_SamUserId"] != "" {
		t.Errorf("unresolved user: sam/user %q (present %v), x_SamUserUnresolved %q, x_SamUserId %q; want empty, true, empty",
			user, ok, v["x_SamUserUnresolved"], v["x_SamUserId"])
	}
	if v["ResourceType"] != "Workflow" || v["ResourceName"] != "triage" {
		t.Errorf("a call with no agent under a workflow root is resource %s %q, want the workflow", v["ResourceType"], v["ResourceName"])
	}
	if v["HostProviderName"] != "ollama" || v["InvoiceIssuerName"] != "ollama" {
		t.Errorf("an unlisted provider is host %q issuer %q, want its provider id", v["HostProviderName"], v["InvoiceIssuerName"])
	}
}

func TestADayThatCanStillGetLateCallsIsMarkedIncomplete(t *testing.T) {
	lateCallsSettled := testDay.AddDate(0, 0, 1).Add(dayCompleteAfterLateCallsGrace)
	for _, tc := range []struct {
		now  time.Time
		want string
	}{
		{testDay.AddDate(0, 0, 1), "false"},
		{lateCallsSettled.Add(-time.Millisecond), "false"},
		{lateCallsSettled, "true"},
	} {
		records := writeFile(t, tc.now, testDay, exportRow(nil))
		if got := byName(records[0], records[1])["x_SamPeriodComplete"]; got != tc.want {
			t.Errorf("now %s: x_SamPeriodComplete = %s, want %s", tc.now, got, tc.want)
		}
	}
}

func TestAnEmptyPeriodIsTheHeaderAlone(t *testing.T) {
	records := writeFile(t, testDay, testDay)
	if len(records) != 1 || !slices.Equal(records[0], Header()) {
		t.Errorf("empty file = %v, want the header row alone", records)
	}
}

func TestAFileThatIsNeverClosedDoesNotDecompress(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWriter(&buf, testAccount, testDay)
	if err != nil {
		t.Fatalf("new writer: %v", err)
	}
	if writeErr := w.WriteDay(testDay.UnixMilli(), []store.SpendExportRow{exportRow(nil)}); writeErr != nil {
		t.Fatalf("write day: %v", writeErr)
	}
	gz, err := gzip.NewReader(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	if _, err := io.ReadAll(gz); err == nil {
		t.Fatal("a file cut off before Close decompressed without error")
	}
}

func TestAnUnknownBucketFailsTheWrite(t *testing.T) {
	w, err := NewWriter(io.Discard, testAccount, testDay)
	if err != nil {
		t.Fatalf("new writer: %v", err)
	}
	if err := w.WriteDay(testDay.UnixMilli(), []store.SpendExportRow{exportRow(func(r *store.SpendExportRow) { r.Bucket = "audio" })}); err == nil {
		t.Fatal("a row in an unknown bucket was written")
	}
}

func TestARowWithNoSkuHasNoMeter(t *testing.T) {
	records := writeFile(t, testDay.AddDate(0, 0, 2), testDay, exportRow(func(r *store.SpendExportRow) {
		r.ModelConfigID, r.ModelName = nil, nil
	}))
	v := byName(records[0], records[1])
	if v["SkuId"] != "" || v["SkuMeter"] != "" {
		t.Errorf("a row with no model has SkuId %q and SkuMeter %q, want both null", v["SkuId"], v["SkuMeter"])
	}
}

func TestAModelWithNoLabelIsDescribedByItsProviderModelID(t *testing.T) {
	records := writeFile(t, testDay.AddDate(0, 0, 2), testDay, exportRow(func(r *store.SpendExportRow) {
		r.ModelLabel = nil
		r.Bucket = store.SpendBucketCacheRead
	}))
	v := byName(records[0], records[1])
	if want := "anthropic.claude-sonnet-4-5 cache read tokens"; v["ChargeDescription"] != want {
		t.Errorf("ChargeDescription = %q, want %q", v["ChargeDescription"], want)
	}
}

func TestACallUnderAWorkflowThatAnAgentStartedIsTheWorkflowsResource(t *testing.T) {
	records := writeFile(t, testDay.AddDate(0, 0, 2), testDay, exportRow(func(r *store.SpendExportRow) {
		r.AgentID, r.AgentName, r.AgentLabel = nil, nil, nil
		r.WorkflowID, r.WorkflowLabel = new("f0000000-0000-0000-0000-000000000001"), new("triage")
		r.RootKind = new("agent")
	}))
	v := byName(records[0], records[1])
	if v["ResourceType"] != "Workflow" || v["ResourceId"] != "f0000000-0000-0000-0000-000000000001" || v["ResourceName"] != "triage" {
		t.Errorf("resource = %s %q %q, want the workflow", v["ResourceType"], v["ResourceId"], v["ResourceName"])
	}
}

func TestTheModelFamilyIsTheFirstWordThatNamesOne(t *testing.T) {
	for _, tc := range []struct{ served, family string }{
		{"anthropic.claude-sonnet-4-5", "Claude"},
		{"gpt-4o", "GPT"},
		{"llama3.1:8b", "Llama"},
		{"deepseek-r1-distill-llama-70b", "DeepSeek"},
		{"Llama-2-7B-Chat-GPTQ", "Llama"},
		{"TheBloke/Mistral-7B-GPTQ", "Mistral"},
		{"o3-mini", ""},
	} {
		if family, _, _ := modelFamily(tc.served); family != tc.family {
			t.Errorf("modelFamily(%q) = %q, want %q", tc.served, family, tc.family)
		}
	}
}

func TestANameThatASpreadsheetWouldRunIsWrittenAsText(t *testing.T) {
	formula := "=HYPERLINK(\"https://example.com\")"
	records := writeFile(t, testDay.AddDate(0, 0, 2), testDay, exportRow(func(r *store.SpendExportRow) {
		r.AgentID, r.AgentName, r.AgentLabel = nil, new(formula), new(formula)
		r.ModelConfigID, r.ModelName, r.ModelLabel = nil, new("+"+formula), new("-"+formula)
	}))
	v := byName(records[0], records[1])
	for _, name := range []string{"ResourceId", "ResourceName", "x_SamAgentId", "SkuId", "SkuPriceId", "ChargeDescription"} {
		if !strings.HasPrefix(v[name], "'") {
			t.Errorf("%s = %q, want it quoted so a spreadsheet shows it as text", name, v[name])
		}
	}
}
