package architecture

// TestMCPSurfaceCarriesNoCardData (docs/adr/0006, charter rule 4 "only tokens
// travel, never a card number"): the MCP surface of the payment provider
// simulator must not be able to carry card data. Two scans:
//
//   - the golden tool registry (the whole advertised surface: every input and
//     output schema property of every tool), and
//   - the Go structs of the adapter (every field name and json tag), so a
//     field is caught before the golden file is even regenerated.
//
// A property whose normalised name is card data (a PAN, a card number, a
// security code, an expiry month/year, a cardholder, a track) fails the build.
// Descriptions may SAY "a card number is never accepted": only names count.

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const mcpGoldenRegistry = "../adapters/inbound/mcp/testdata/tool_registry.golden.json"

// cardDataSubstrings are fragments no property name may contain once
// lower-cased and stripped of "_" and "-".
var cardDataSubstrings = []string{
	"card", "cvv", "cvc", "securitycode", "expirymonth", "expiryyear", "expmonth", "expyear",
	"cardholder", "holdername", "primaryaccountnumber", "accountnumber", "iban", "track1", "track2", "magstripe",
}

// cardDataExact are short names that are card data only as a whole word
// ("pan" must not flag "company" or "expand").
var cardDataExact = []string{"pan", "number", "expiry", "expirydate", "expiration", "cid", "csc", "cvn"}

func normaliseName(name string) string {
	return strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(name))
}

// cardDataName reports why name is card data, or "".
func cardDataName(name string) string {
	n := normaliseName(name)
	for _, s := range cardDataSubstrings {
		if strings.Contains(n, s) {
			return "contains " + strconv.Quote(s)
		}
	}
	for _, e := range cardDataExact {
		if n == e {
			return "is " + strconv.Quote(e)
		}
	}
	return ""
}

// schemaPropertyNames collects every property name of a decoded JSON schema,
// at any depth (properties, items, nested objects).
func schemaPropertyNames(node any, out map[string]bool) {
	switch v := node.(type) {
	case map[string]any:
		if props, ok := v["properties"].(map[string]any); ok {
			for name, child := range props {
				out[name] = true
				schemaPropertyNames(child, out)
			}
		}
		for key, child := range v {
			if key != "properties" {
				schemaPropertyNames(child, out)
			}
		}
	case []any:
		for _, child := range v {
			schemaPropertyNames(child, out)
		}
	}
}

// registryViolations scans a tool registry document (the golden file's
// shape: an array of tools).
func registryViolations(doc []byte) ([]string, error) {
	var tools []map[string]any
	if err := json.Unmarshal(doc, &tools); err != nil {
		return nil, err
	}
	var out []string
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		if why := cardDataName(name); why != "" {
			out = append(out, "tool name "+name+" "+why)
		}
		names := map[string]bool{}
		for _, schema := range []string{"inputSchema", "outputSchema"} {
			schemaPropertyNames(tool[schema], names)
		}
		for prop := range names {
			if why := cardDataName(prop); why != "" {
				out = append(out, "tool "+name+": property "+prop+" "+why)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// fieldNames returns the Go name and the json tag name of one struct field.
func fieldNames(field *ast.Field) []string {
	var names []string
	for _, id := range field.Names {
		names = append(names, id.Name)
	}
	if field.Tag != nil {
		raw, _ := strconv.Unquote(field.Tag.Value)
		if jsonName, _, _ := strings.Cut(reflect.StructTag(raw).Get("json"), ","); jsonName != "" && jsonName != "-" {
			names = append(names, jsonName)
		}
	}
	return names
}

// sourceViolations scans one Go source for struct field names and json tags
// that are card data.
func sourceViolations(t *testing.T, path string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		st, ok := n.(*ast.StructType)
		if !ok {
			return true
		}
		for _, field := range st.Fields.List {
			for _, name := range fieldNames(field) {
				if why := cardDataName(name); why != "" {
					out = append(out, fset.Position(field.Pos()).String()+": field "+name+" "+why)
				}
			}
		}
		return true
	})
	return out
}

func TestMCPSurfaceCarriesNoCardData(t *testing.T) {
	doc, err := os.ReadFile(mcpGoldenRegistry)
	if err != nil {
		t.Fatalf("read the golden tool registry (the sensor would pass vacuously without it): %v", err)
	}
	violations, err := registryViolations(doc)
	if err != nil {
		t.Fatalf("decode %s: %v", mcpGoldenRegistry, err)
	}
	for _, v := range violations {
		t.Errorf("golden registry: %s", v)
	}

	files, err := filepath.Glob(filepath.Join(mcpAdapterDir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no adapter sources under %s (%v): the sensor is looking in the wrong place", mcpAdapterDir, err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		for _, v := range sourceViolations(t, file) {
			t.Errorf("adapter source: %s", v)
		}
	}
}

// The sensor must be able to fail: card-data names are flagged at any depth of
// a schema and in a struct, and the legitimate vocabulary of this service is
// not.
func TestMCPCardDataSensorFailsOnBadFixtures(t *testing.T) {
	bad := `[{"name":"authorize_card","inputSchema":{"type":"object","properties":{
		"paymentMethod":{"type":"object","properties":{"cardNumber":{"type":"string"},"cvv":{"type":"string"}}},
		"pan":{"type":"string"},"expiry_month":{"type":"integer"}}},
		"outputSchema":{"type":"object","properties":{"holders":{"type":"array","items":{"type":"object","properties":{"cardholderName":{"type":"string"}}}}}}}]`
	got, err := registryViolations([]byte(bad))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"authorize_card", "cardNumber", "cvv", "pan", "expiry_month", "cardholderName"} {
		found := false
		for _, v := range got {
			if strings.Contains(v, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("the sensor did not flag %q in the bad registry: %v", want, got)
		}
	}

	good := `[{"name":"mint_test_token","inputSchema":{"type":"object","properties":{"scenario":{"type":"string"},"suffix":{"type":"string"},"idempotencyKey":{"type":"string"}}},
		"outputSchema":{"type":"object","properties":{"token":{"type":"string"},"expiresAt":{"type":"string"},"company":{"type":"string"},"expand":{"type":"string"}}}}]`
	if got, err := registryViolations([]byte(good)); err != nil || len(got) != 0 {
		t.Errorf("the legitimate vocabulary was flagged: %v, %v", got, err)
	}

	dir := t.TempDir()
	badSrc := filepath.Join(dir, "bad.go")
	if err := os.WriteFile(badSrc, []byte("package x\ntype in struct {\n\tCardNumber string `json:\"cardNumber\"`\n\tToken string `json:\"cvc\"`\n\tPAN string\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := sourceViolations(t, badSrc); len(got) < 4 {
		t.Errorf("the source scan flagged %d of the 4 card-data names: %v", len(got), got)
	}
	goodSrc := filepath.Join(dir, "good.go")
	if err := os.WriteFile(goodSrc, []byte("package x\ntype in struct {\n\tScenario string `json:\"scenario\"`\n\tToken string `json:\"token,omitempty\"`\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := sourceViolations(t, goodSrc); len(got) != 0 {
		t.Errorf("the legitimate struct was flagged: %v", got)
	}
}
