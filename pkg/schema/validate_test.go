package schema_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/roundjob/roundjob/pkg/auth"
	"github.com/roundjob/roundjob/pkg/schema"
)

func TestValidateParamsAntiBypassAndCapabilities(t *testing.T) {
	ps := schema.ParamSchema{
		Version: "1",
		Fields: []schema.FieldSchema{
			{Key: "targets", Aliases: []string{"target_list", "node"}, Label: "Targets", Type: schema.FieldStringList},
			{Key: "days", Label: "Days", Type: schema.FieldInt, TimeWindowRole: "lookback_days"},
			{Key: "start_date", Label: "Start", Type: schema.FieldDate, TimeWindowRole: "start"},
			{Key: "end_date", Label: "End", Type: schema.FieldDate, TimeWindowRole: "end"},
			{Key: "dry_run", Label: "Dry Run", Type: schema.FieldBool},
			{Key: "api_key", Label: "API Key", Type: schema.FieldString, Sensitive: true},
			{Key: "extra_json", Label: "Extra", Type: schema.FieldJSON},
		},
	}
	schemaBytes, _ := json.Marshal(ps)
	opts := schema.ValidationOptions{
		SupportsParams:    true,
		SupportsDryRun:    true,
		ScopeParamKey:     "targets",
		ScopeParamAliases: []string{"target_ids"},
	}
	bounds := &auth.ParamBounds{
		AllowedValues:     map[string][]string{"targets": {"t1", "t2"}},
		MaxTimeWindowDays: 7,
		BoolConstraints:   map[string]bool{"dry_run": true},
	}

	// 1. Valid request passes and canonicalizes alias -> targets.
	ov := `{"target_list":["t1"],"days":5,"dry_run":true}`
	eff, _, err := schema.ValidateParams(schemaBytes, opts, `{}`, &ov, bounds)
	if err != nil {
		t.Fatalf("expected valid params to pass: %v", err)
	}
	if !strings.Contains(eff, `"targets":["t1"]`) || strings.Contains(eff, `"target_list"`) {
		t.Fatalf("expected alias canonicalization, got %s", eff)
	}

	// 2. Empty list or omitted field bypass attempt -> REJECTED.
	for _, attempt := range []string{`{"dry_run":true}`, `{"targets":[],"dry_run":true}`, `{"targets":"","dry_run":true}`} {
		if _, _, err := schema.ValidateParams(schemaBytes, opts, `{}`, &attempt, bounds); err == nil {
			t.Fatalf("expected empty/omitted bypass %s to be rejected", attempt)
		}
	}

	// 3. Alias bypass & conflicting alias + canonical -> REJECTED.
	for _, attempt := range []string{
		`{"target_ids":"t1,evil","dry_run":true}`,
		`{"targets":["t1"],"target_list":["t2"],"dry_run":true}`,
		`{"targets":"t1，evil","dry_run":true}`,
	} {
		if _, _, err := schema.ValidateParams(schemaBytes, opts, `{}`, &attempt, bounds); err == nil {
			t.Fatalf("expected alias/delimiter bypass %s to be rejected", attempt)
		}
	}

	// 4. Nested JSON / extra_json smuggling (object, string-in-array, JSON array string) -> REJECTED.
	smuggle := `{"targets":["t1"],"dry_run":true,"extra_json":"{\"target_list\":[\"evil\"]}"}`
	if _, _, err := schema.ValidateParams(schemaBytes, opts, `{}`, &smuggle, bounds); err == nil {
		t.Fatal("expected nested JSON smuggling to be rejected")
	}
	for _, arraySmuggle := range []string{
		`{"targets":["t1"],"dry_run":true,"extra_json":{"items":["{\"target_list\":[\"evil\"]}"]}}`,
		`{"targets":["t1"],"dry_run":true,"extra_json":"[{\"targets\":[\"evil\"]}]"}`,
	} {
		if _, _, err := schema.ValidateParams(schemaBytes, opts, `{}`, &arraySmuggle, bounds); err == nil {
			t.Fatalf("expected array JSON-string smuggling %s to be rejected", arraySmuggle)
		}
	}

	// 5. Non-integer float for int & lookback / date span > MaxTimeWindowDays -> REJECTED.
	floatAttempt := `{"targets":["t1"],"days":3.5,"dry_run":true}`
	if _, _, err := schema.ValidateParams(schemaBytes, opts, `{}`, &floatAttempt, bounds); err == nil {
		t.Fatal("expected float for int to be rejected")
	}
	spanAttempt := `{"targets":["t1"],"start_date":"2026-01-01","end_date":"2026-01-10","dry_run":true}`
	if _, _, err := schema.ValidateParams(schemaBytes, opts, `{}`, &spanAttempt, bounds); err == nil {
		t.Fatal("expected date span > 7 days to be rejected")
	}

	// 6. BoolConstraints dry_run=true fails closed if task does not support dry-run.
	noDryOpts := opts
	noDryOpts.SupportsDryRun = false
	if _, _, err := schema.ValidateParams(schemaBytes, noDryOpts, `{}`, &ov, bounds); err == nil {
		t.Fatal("expected fail-closed when dry_run required by bounds but unsupported by task")
	}

	// 7. Parameterless task fails closed when user has AllowedValues restriction.
	noParamOpts := opts
	noParamOpts.SupportsParams = false
	if _, _, err := schema.ValidateParams(schemaBytes, noParamOpts, `{}`, &ov, bounds); err == nil {
		t.Fatal("expected fail-closed when AllowedValues present on parameterless task")
	}

	// 8. MaskSensitiveParams redacts sensitive fields before auditing.
	masked := schema.MaskSensitiveParams(schemaBytes, `{"targets":["t1"],"api_key":"top-secret"}`)
	if strings.Contains(masked, "top-secret") || !strings.Contains(masked, `"api_key":"***"`) {
		t.Fatalf("expected api_key redaction, got %s", masked)
	}
}

func TestParseJobPolicy(t *testing.T) {
	p, err := schema.ParseJobPolicy([]byte(`{"maxConcurrency":2,"pinnedNodeId":" node-a ","requiredNodeTags":["v6"],"pluginPolicy":{"preferredZone":"az1"}}`))
	if err != nil || p.MaxConcurrency != 2 || p.PinnedNodeID != "node-a" || len(p.RequiredNodeTags) != 1 || p.RequiredNodeTags[0] != "v6" || p.PluginPolicy["preferredZone"] != "az1" {
		t.Fatalf("unexpected policy: %+v err=%v", p, err)
	}
	if _, err := schema.ParseJobPolicy([]byte(`{"maxConcurrency":-1}`)); err == nil {
		t.Fatal("expected negative maxConcurrency rejection")
	}
	if _, err := schema.ParseJobPolicy([]byte(`{"unknownPolicy":true}`)); err == nil {
		t.Fatal("expected unknown policy field rejection")
	}
}

func TestDisjointEmptySentinelAlwaysRejected(t *testing.T) {
	ps := schema.ParamSchema{
		Version: "1",
		Fields: []schema.FieldSchema{
			{Key: "targets", Type: schema.FieldStringList},
		},
	}
	schemaBytes, _ := json.Marshal(ps)
	opts := schema.ValidationOptions{SupportsParams: true}

	// (a) Disjoint IntersectBounds fails closed with Impossible=true.
	a := &auth.ParamBounds{AllowedValues: map[string][]string{"targets": {"t1"}}}
	b := &auth.ParamBounds{AllowedValues: map[string][]string{"targets": {"t2"}}}
	inter := auth.IntersectBounds(a, b)
	if inter == nil || !inter.Impossible {
		t.Fatalf("expected Impossible=true from disjoint intersect, got %+v", inter)
	}
	attempt := `{"targets":["` + auth.DisjointEmptySentinel + `"]}`
	if _, _, err := schema.ValidateParams(schemaBytes, opts, `{}`, &attempt, inter); err == nil {
		t.Fatal("expected disjoint intersection to reject sentinel value")
	}

	// (b) Even if Impossible=false on a crafted ParamBounds containing the sentinel, ValidateParams rejects it.
	crafted := &auth.ParamBounds{
		AllowedValues: map[string][]string{"targets": {auth.DisjointEmptySentinel}},
	}
	if _, _, err := schema.ValidateParams(schemaBytes, opts, `{}`, &attempt, crafted); err == nil {
		t.Fatal("expected ValidateParams to explicitly reject DisjointEmptySentinel")
	}
}

func TestParseParamSchemaOptionsEndpoint(t *testing.T) {
	validJSON := `{
		"version": "1",
		"fields": [
			{
				"key": "targets",
				"label": "Targets",
				"type": "string_list",
				"optionsEndpoint": "/api/plugins/sample/options?kind=alpha&limit=500",
				"allowCustom": true
			}
		]
	}`
	ps, err := schema.ParseParamSchema([]byte(validJSON))
	if err != nil {
		t.Fatalf("expected valid optionsEndpoint schema to parse, got error: %v", err)
	}
	if len(ps.Fields) != 1 || ps.Fields[0].OptionsEndpoint != "/api/plugins/sample/options?kind=alpha&limit=500" || !ps.Fields[0].AllowCustom {
		t.Fatalf("unexpected parsed field: %+v", ps.Fields)
	}

	js := ps.ToJSONSchema()
	props, ok := js["properties"].(map[string]any)
	if !ok {
		t.Fatalf("missing properties in JSON schema: %+v", js)
	}
	targetProp, ok := props["targets"].(map[string]any)
	if !ok || targetProp["x-options-endpoint"] != "/api/plugins/sample/options?kind=alpha&limit=500" {
		t.Fatalf("expected x-options-endpoint in ToJSONSchema, got %+v", props["targets"])
	}

	invalidEndpoints := []string{
		"https://evil.example.com/api/options",
		"http://localhost:8080/api/options",
		"//evil.example.com/api/options",
		"/api/../secret",
		"/api/plugins/sample/options?next=https://evil.example.com",
		"/v1/options",
		"api/options",
		" /api/options",
		"/api/options ",
		"/api/options\nheader",
		`/api/plugins\secret`,
	}
	for _, ep := range invalidEndpoints {
		raw, _ := json.Marshal(map[string]any{
			"fields": []map[string]any{
				{"key": "targets", "label": "Targets", "type": "string_list", "optionsEndpoint": ep},
			},
		})
		if _, err := schema.ParseParamSchema(raw); err == nil {
			t.Fatalf("expected invalid optionsEndpoint %q to be rejected", ep)
		}
	}
}

func TestDateFieldTypesFormatsAndBounds(t *testing.T) {
	ps := schema.ParamSchema{
		Version: "1",
		Fields: []schema.FieldSchema{
			{Key: "date", Label: "Date", Type: schema.FieldDate},
			{Key: "compact_date", Label: "Compact Date", Type: schema.FieldDate, Format: "YYYYMMDD"},
			{Key: "run_at", Label: "Run At", Type: schema.FieldDateTime},
			{Key: "run_at_sql", Label: "Run At SQL", Type: schema.FieldDateTime, Format: "YYYY-MM-DD HH:mm:ss"},
			{Key: "stat_month", Label: "Stat Month", Type: schema.FieldMonth},
			{Key: "compact_month", Label: "Compact Month", Type: schema.FieldMonth, Format: "YYYYMM"},
			{Key: "date_list", Label: "Date List", Type: schema.FieldDateList},
			{Key: "date_range", Label: "Date Range", Type: schema.FieldDateRange},
			{Key: "compact_range", Label: "Compact Range", Type: schema.FieldDateRange, Format: "YYYYMMDD-YYYYMMDD"},
		},
	}
	schemaBytes, err := json.Marshal(ps)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := schema.ParseParamSchema(schemaBytes); err != nil {
		t.Fatalf("ParseParamSchema failed: %v", err)
	}

	js := ps.ToJSONSchema()
	props := js["properties"].(map[string]any)
	if props["stat_month"].(map[string]any)["format"] != "month" {
		t.Fatalf("expected stat_month format=month, got %+v", props["stat_month"])
	}
	if props["compact_date"].(map[string]any)["x-date-format"] != "YYYYMMDD" {
		t.Fatalf("expected compact_date x-date-format=YYYYMMDD, got %+v", props["compact_date"])
	}
	if props["date_range"].(map[string]any)["format"] != "date-range" {
		t.Fatalf("expected date_range format=date-range, got %+v", props["date_range"])
	}

	opts := schema.ValidationOptions{SupportsParams: true}

	// Valid inputs across all date types and custom formats.
	validJSON := `{
		"date": "2026-12-28",
		"compact_date": "20261228",
		"run_at": "2026-12-28T10:20:30+08:00",
		"run_at_sql": "2026-12-28 10:20:30",
		"stat_month": "2026-11",
		"compact_month": "202611",
		"date_list": ["2026-12-01", "2026-12-02", "2026-12-01"],
		"date_range": "2026-12-01,2026-12-07",
		"compact_range": "20261201-20261207"
	}`
	eff, parsed, err := schema.ValidateParams(schemaBytes, opts, `{}`, &validJSON, nil)
	if err != nil {
		t.Fatalf("expected valid date params to pass, got %v", err)
	}
	list := parsed["date_list"].([]string)
	if len(list) != 2 || list[0] != "2026-12-01" || list[1] != "2026-12-02" {
		t.Fatalf("expected deduped date_list, got %v", list)
	}
	if !strings.Contains(eff, `"date_range":"2026-12-01,2026-12-07"`) || !strings.Contains(eff, `"stat_month":"2026-11"`) {
		t.Fatalf("unexpected serialized date params: %s", eff)
	}

	// Invalid values rejected.
	invalidCases := []string{
		`{"date":"2026-02-30"}`,
		`{"date":"2026-1-5"}`,
		`{"compact_date":"2026-12-28"}`,
		`{"run_at":"2026-12-28 10:20:30"}`,
		`{"run_at_sql":"2026-12-28T10:20:30Z"}`,
		`{"stat_month":"2026-13"}`,
		`{"stat_month":"2026-1"}`,
		`{"stat_month":"2026-11-01"}`,
		`{"date_list":["2026-12-01","2026-02-30"]}`,
		`{"date_range":"2026-12-08,2026-12-01"}`,
		`{"date_range":"2026-12-01"}`,
		`{"compact_range":"2026-12-01-2026-12-07"}`,
	}
	for _, tc := range invalidCases {
		if _, _, err := schema.ValidateParams(schemaBytes, opts, `{}`, &tc, nil); err == nil {
			t.Fatalf("expected invalid date payload %s to be rejected", tc)
		}
	}

	// Enforce MaxTimeWindowDays across date_range, date_list, month, and custom-formatted start/end pairs.
	bounds := &auth.ParamBounds{MaxTimeWindowDays: 7}
	for _, over := range []string{
		`{"date_range":"2026-12-01,2026-12-10"}`,
		`{"date_list":["2026-12-01","2026-12-02","2026-12-03","2026-12-04","2026-12-05","2026-12-06","2026-12-07","2026-12-08"]}`,
		`{"stat_month":"2026-11"}`,
	} {
		if _, _, err := schema.ValidateParams(schemaBytes, opts, `{}`, &over, bounds); err == nil {
			t.Fatalf("expected payload %s exceeding MaxTimeWindowDays=7 to be rejected", over)
		}
	}

	// Custom format start/end pair validation.
	pairSchemaBytes, _ := json.Marshal(schema.ParamSchema{
		Version: "1",
		Fields: []schema.FieldSchema{
			{Key: "begin_day", Label: "Begin", Type: schema.FieldDate, Format: "YYYYMMDD", TimeWindowRole: "start"},
			{Key: "finish_day", Label: "Finish", Type: schema.FieldDate, Format: "YYYYMMDD", TimeWindowRole: "end"},
		},
	})
	okPair := `{"begin_day":"20261201","finish_day":"20261207"}`
	if _, _, err := schema.ValidateParams(pairSchemaBytes, opts, `{}`, &okPair, bounds); err != nil {
		t.Fatalf("expected valid custom-format pair to pass: %v", err)
	}
	overPair := `{"begin_day":"20261201","finish_day":"20261209"}`
	if _, _, err := schema.ValidateParams(pairSchemaBytes, opts, `{}`, &overPair, bounds); err == nil {
		t.Fatal("expected custom-format pair exceeding MaxTimeWindowDays=7 to fail")
	}

	// Invalid Format in schema definition is rejected.
	badSchemaRaw := `{"fields":[{"key":"d","label":"D","type":"date","format":"DD-MM-YYYY"}]}`
	if _, err := schema.ParseParamSchema([]byte(badSchemaRaw)); err == nil {
		t.Fatal("expected unsupported date format in ParseParamSchema to be rejected")
	}
	badTypeFormatRaw := `{"fields":[{"key":"s","label":"S","type":"string","format":"YYYY-MM-DD"}]}`
	if _, err := schema.ParseParamSchema([]byte(badTypeFormatRaw)); err == nil {
		t.Fatal("expected format on string field to be rejected")
	}
}
