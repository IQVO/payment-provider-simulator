package mcp_test

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// update regenerates testdata/tool_registry.golden.json:
//
//	go test ./internal/adapters/inbound/mcp -run TestToolRegistryGolden -update
var update = flag.Bool("update", false, "rewrite the MCP tool registry golden file")

// wantTools is the curated tool set (docs/adr/0006) with the authority level
// each declares (Agentic Standard v2): two reads and one write.
var wantTools = map[string]string{
	"explain_payment": "L1",
	"list_scenarios":  "L1",
	"mint_test_token": "L3",
}

// maxTools is the tool budget. Raising it is a deliberate, reviewed act (an
// ADR 0006 amendment).
const maxTools = 3

const authorityKey = "com.warehouse/authority"

var (
	toolNaming = regexp.MustCompile(`^[a-z]+(_[a-z]+)+$`)
	argNaming  = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*$`)
)

func listTools(t *testing.T) []*sdk.Tool {
	t.Helper()
	res, err := newHarness(t).session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	sort.Slice(res.Tools, func(i, j int) bool { return res.Tools[i].Name < res.Tools[j].Name })
	return res.Tools
}

// The advertised set is exactly the curated one, within the budget, snake_case
// verb_noun, described, each argument lowerCamelCase and documented, and each
// tool declares its authority level under com.warehouse/authority.
func TestToolSurface(t *testing.T) {
	tools := listTools(t)
	if len(tools) > maxTools {
		t.Fatalf("advertised %d tools, over the budget of %d", len(tools), maxTools)
	}
	got := map[string]string{}
	for _, tool := range tools {
		level, _ := tool.Meta[authorityKey].(string)
		got[tool.Name] = level
		if !toolNaming.MatchString(tool.Name) {
			t.Errorf("tool %q is not snake_case verb_noun", tool.Name)
		}
		if tool.Description == "" {
			t.Errorf("tool %q has no description", tool.Name)
		}
		if tool.Annotations == nil {
			t.Errorf("tool %q has no annotations", tool.Name)
			continue
		}
		if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
			t.Errorf("tool %q must be annotated closed-world: it reads and writes only this service", tool.Name)
		}
		checkArguments(t, tool)
	}
	if len(got) != len(wantTools) {
		t.Fatalf("advertised tools %v, want exactly %v", got, wantTools)
	}
	for name, level := range wantTools {
		if got[name] != level {
			t.Errorf("tool %s declares authority %q, want %q", name, got[name], level)
		}
	}
}

// A read tool (L1/L2) is annotated read-only; the L3 write is not, is never
// destructive (it only adds an idempotency record) and is idempotent (the same
// key and arguments give the same answer).
func TestAnnotationsFollowTheAuthorityLevel(t *testing.T) {
	for _, tool := range listTools(t) {
		level, _ := tool.Meta[authorityKey].(string)
		a := tool.Annotations
		switch level {
		case "L1", "L2":
			if !a.ReadOnlyHint {
				t.Errorf("%s is %s but not annotated read-only", tool.Name, level)
			}
		case "L3":
			if a.ReadOnlyHint {
				t.Errorf("%s is L3 but annotated read-only", tool.Name)
			}
			if a.DestructiveHint == nil || *a.DestructiveHint {
				t.Errorf("%s must declare destructiveHint=false: it adds a token record, nothing is deleted", tool.Name)
			}
			if !a.IdempotentHint {
				t.Errorf("%s must be annotated idempotent: its idempotencyKey makes a retry return the first answer", tool.Name)
			}
		default:
			t.Errorf("%s declares no valid authority level (%q)", tool.Name, level)
		}
	}
}

func checkArguments(t *testing.T, tool *sdk.Tool) {
	t.Helper()
	schema, isMap := tool.InputSchema.(map[string]any)
	if !isMap {
		t.Errorf("tool %q input schema = %T", tool.Name, tool.InputSchema)
		return
	}
	props, _ := schema["properties"].(map[string]any)
	for arg, p := range props {
		if !argNaming.MatchString(arg) {
			t.Errorf("tool %q argument %q is not lowerCamelCase", tool.Name, arg)
		}
		if d, _ := p.(map[string]any)["description"].(string); d == "" {
			t.Errorf("tool %q argument %q has no description", tool.Name, arg)
		}
	}
}

// requiredOf returns the sorted required argument names of a tool.
func requiredOf(t *testing.T, tool *sdk.Tool) string {
	t.Helper()
	schema := tool.InputSchema.(map[string]any)
	req, _ := schema["required"].([]any)
	var names []string
	for _, r := range req {
		if s, ok := r.(string); ok {
			names = append(names, s)
		}
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// Every optional input is published as optional (the suffix), every mandatory
// one as required.
func TestOptionalInputsAreNotRequired(t *testing.T) {
	want := map[string]string{
		"list_scenarios":  "",
		"explain_payment": "authorizationId",
		"mint_test_token": "idempotencyKey,scenario",
	}
	for _, tool := range listTools(t) {
		if got := requiredOf(t, tool); got != want[tool.Name] {
			t.Errorf("%s requires [%s], want [%s]", tool.Name, got, want[tool.Name])
		}
	}
}

// writeSeams are the identifiers the L1 tools' source must never reference:
// the transactional seams and the write use cases of the REST adapter. The
// only write the adapter has is IssueToken, in tools_mint.go.
var writeSeams = []string{
	"UnitOfWork", "Save", "Claim", "Complete", "PurgeExpired",
	"Authorize", "Capture", "Refund", "Void", "Reduce", "Reauthorize",
}

func seamViolations(src, name string) []string {
	var out []string
	for _, seam := range writeSeams {
		if regexp.MustCompile(`\b` + seam + `\b`).MatchString(src) {
			out = append(out, name+" references "+seam+", a write seam of the hold")
		}
	}
	return out
}

func adapterSources(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(src)
	}
	if len(out) == 0 {
		t.Fatal("no non-test sources found in the adapter: the sensor is looking in the wrong place")
	}
	return out
}

// The adapter touches the hold only through the read use case: no source of
// it references a write seam, and IssueToken (the one L3 write) is referenced
// from tools_mint.go and deps.go only.
func TestOnlyTheMintToolWrites(t *testing.T) {
	for name, src := range adapterSources(t) {
		for _, v := range seamViolations(src, name) {
			t.Error(v)
		}
		if regexp.MustCompile(`\.IssueToken\.Execute`).MatchString(src) && name != "tools_mint.go" {
			t.Errorf("%s executes IssueToken: the mint tool (tools_mint.go) is the only write", name)
		}
	}
}

func TestSeamSensorFailsOnWriteSeams(t *testing.T) {
	for _, src := range []string{"d.UnitOfWork.Do(ctx", "repo.Save(ctx, a)", "usecases.Capture{Deps: d}", "usecases.Void{}"} {
		if len(seamViolations(src, "fixture.go")) == 0 {
			t.Errorf("a write seam was not flagged: %q", src)
		}
	}
	if got := seamViolations("d.GetAuthorization.Execute(ctx, id) // reads the hold; ports.ErrNotFound", "tools_explain.go"); len(got) != 0 {
		t.Errorf("a read was flagged: %v", got)
	}
}

// TestToolRegistryGolden pins the whole advertised registry (names,
// descriptions, annotations, authority meta, input AND output schemas) byte
// for byte, so any change to what an MCP client sees shows up as a reviewed
// golden diff.
func TestToolRegistryGolden(t *testing.T) {
	got, err := json.MarshalIndent(listTools(t), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')

	path := filepath.Join("testdata", "tool_registry.golden.json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("the MCP tool registry drifted from %s; review the change and re-run with -update.\ngot:\n%s", path, got)
	}
}
