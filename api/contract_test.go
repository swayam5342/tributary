// Package api holds the contract. This test checks web/src/api/schema.ts, which is
// written by hand, against openapi.yaml, so the two can't drift apart unnoticed.
package api

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// notInTheClient are operations the web app reaches some other way than its typed
// client, so schema.ts leaves them out on purpose.
var notInTheClient = map[string]string{
	"GET /api/v1/auth/google/start":                "a link the browser follows to Google",
	"GET /api/v1/auth/google/callback":             "Google sends the browser here",
	"GET /api/v1/storage/google/callback":          "Google sends the browser here",
	"POST /api/v1/files":                           "uploads.tsx sends it with XMLHttpRequest, for progress",
	"PUT /api/v1/uploads/{id}/chunk":               "uploads.tsx sends it with XMLHttpRequest, for progress",
	"GET /api/v1/files/{id}":                       "only API keys use it",
	"GET /api/v1/files/match":                      "only API keys use it",
	"GET /api/v1/stats":                            "only API keys use it",
	"GET /api/v1/files/{id}/content":               "a link, or the address of a picture or video",
	"POST /api/v1/storage/connections/{id}/picker": "drive-picker.js, in its popup",
	"POST /api/v1/storage/connections/{id}/import": "drive-picker.js, in its popup",
}

var methods = []string{"get", "put", "post", "patch", "delete"}

func TestSchemaTSMatchesTheContract(t *testing.T) {
	raw, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths      map[string]map[string]any
		Components struct{ Schemas map[string]map[string]any }
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("read openapi.yaml: %v", err)
	}
	src, err := os.ReadFile("../web/src/api/schema.ts")
	if err != nil {
		t.Fatal(err)
	}
	ts := stripComments(string(src))

	// Every operation in one is in the other, apart from the ones listed above.
	tsOps := map[string]string{}
	for _, path := range members(t, block(t, ts, "export interface paths {")) {
		for _, op := range members(t, inner(t, path.typ)) {
			tsOps[strings.ToUpper(op.name)+" "+path.name] = op.typ
		}
	}
	var problems []string
	for path, ops := range spec.Paths {
		for _, m := range methods {
			if _, ok := ops[m]; !ok {
				continue
			}
			op := strings.ToUpper(m) + " " + path
			_, skipped := notInTheClient[op]
			tsOp, inTS := tsOps[op]
			switch {
			case inTS && skipped:
				problems = append(problems, op+": in schema.ts and in notInTheClient; take it off the list")
			case !inTS && !skipped:
				problems = append(problems, op+": in openapi.yaml but not schema.ts")
			case inTS:
				opSpec, _ := ops[m].(map[string]any)
				problems = append(problems, compareBody(t, op, opSpec, tsOp, spec.Components.Schemas)...)
			}
			delete(tsOps, op)
		}
	}
	for op := range tsOps {
		problems = append(problems, op+": in schema.ts but not openapi.yaml")
	}
	for op := range notInTheClient {
		method, path, _ := strings.Cut(op, " ")
		if _, ok := spec.Paths[path][strings.ToLower(method)]; !ok {
			problems = append(problems, op+": in notInTheClient but not openapi.yaml")
		}
	}

	// Every schema schema.ts has is in the contract, with the same fields and types.
	// The contract may have more: schema.ts can write a small one inline.
	for _, s := range members(t, block(t, ts, "  schemas: {")) {
		want, ok := spec.Components.Schemas[s.name]
		if !ok {
			problems = append(problems, s.name+": in schema.ts but not openapi.yaml")
			continue
		}
		problems = append(problems, compare(s.name, want, s.typ)...)
	}

	sort.Strings(problems)
	for _, p := range problems {
		t.Error(p)
	}
}

// compareBody checks an operation's JSON request body. schema.ts names it as the
// first argument of JsonOperation or IdJsonOperation, or writes the operation out
// with a requestBody member.
func compareBody(t *testing.T, op string, spec map[string]any, tsOp string, schemas map[string]map[string]any) []string {
	t.Helper()
	var body string
	if name, args, ok := strings.Cut(tsOp, "<"); ok && (name == "JsonOperation" || name == "IdJsonOperation") {
		body = strings.TrimSpace(split(strings.TrimSuffix(args, ">"), ',')[0])
	} else if strings.HasPrefix(tsOp, "{") {
		for _, m := range members(t, inner(t, tsOp)) {
			if m.name == "requestBody" && m.typ != "never" {
				if b, ok := strings.CutPrefix(m.typ, "JsonRequest<"); ok {
					body = strings.TrimSuffix(b, ">")
				} else {
					body = m.typ
				}
			}
		}
	}
	reqBody, _ := spec["requestBody"].(map[string]any)
	content, _ := reqBody["content"].(map[string]any)
	jsonBody, _ := content["application/json"].(map[string]any)
	want, _ := jsonBody["schema"].(map[string]any)
	switch {
	case want == nil && body == "":
		return nil
	case want == nil:
		return []string{op + ": schema.ts has a JSON body, openapi.yaml has none"}
	case body == "":
		return []string{op + ": openapi.yaml has a JSON body, schema.ts has none"}
	}
	// A body schema.ts writes inline is checked against the schema the contract names.
	if ref, ok := want["$ref"].(string); ok && strings.HasPrefix(body, "{") {
		name := strings.TrimPrefix(ref, "#/components/schemas/")
		return compare(op+" body ("+name+")", schemas[name], body)
	}
	return compare(op+" body", want, body)
}

// compare checks a TypeScript type against a schema from the contract.
func compare(where string, schema map[string]any, ts string) []string {
	alts := split(ts, '|')
	for i := range alts {
		alts[i] = strings.TrimSpace(alts[i])
	}
	nullable := slices.Contains(alts, "null")
	alts = slices.DeleteFunc(alts, func(a string) bool { return a == "null" })
	var problems []string
	if wantNull, _ := schema["nullable"].(bool); wantNull != nullable {
		problems = append(problems, fmt.Sprintf("%s: nullable is %v in openapi.yaml but %v in schema.ts", where, wantNull, nullable))
	}
	ts = strings.Join(alts, " | ")
	fail := func(want string) []string {
		return append(problems, fmt.Sprintf("%s: openapi.yaml says %s, schema.ts says %s", where, want, ts))
	}

	if ref, ok := schema["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/components/schemas/")
		if m := tsRef.FindStringSubmatch(ts); m == nil || m[1] != name {
			return fail(name)
		}
		return problems
	}
	if enum, ok := schema["enum"].([]any); ok {
		var want, got []string
		for _, v := range enum {
			want = append(want, fmt.Sprint(v))
		}
		for _, a := range alts {
			got = append(got, strings.Trim(a, `"`))
		}
		sort.Strings(want)
		sort.Strings(got)
		if !slices.Equal(want, got) {
			return fail("one of " + strings.Join(want, ", "))
		}
		return problems
	}
	switch kind, _ := schema["type"].(string); kind {
	case "string", "boolean":
		if ts != kind {
			return fail(kind)
		}
	case "integer", "number":
		if ts != "number" {
			return fail(kind)
		}
	case "array":
		elem, ok := strings.CutSuffix(ts, "[]")
		if !ok {
			return fail("an array")
		}
		items, _ := schema["items"].(map[string]any)
		elem = strings.TrimSuffix(strings.TrimPrefix(elem, "("), ")")
		problems = append(problems, compare(where+"[]", items, elem)...)
	case "object", "":
		props, _ := schema["properties"].(map[string]any)
		if props == nil {
			if free, _ := schema["additionalProperties"].(bool); !free {
				return fail("an object this test can't read yet; teach it")
			}
			if ts != "Record<string, unknown>" {
				return fail("Record<string, unknown>")
			}
			return problems
		}
		if !strings.HasPrefix(ts, "{") {
			return fail("an object")
		}
		required := map[string]bool{}
		if list, ok := schema["required"].([]any); ok {
			for _, r := range list {
				required[fmt.Sprint(r)] = true
			}
		}
		got := map[string]bool{}
		fields, err := membersOf(strings.TrimSuffix(strings.TrimPrefix(ts, "{"), "}"))
		if err != nil {
			return append(problems, where+": "+err.Error())
		}
		for _, f := range fields {
			got[f.name] = true
			prop, ok := props[f.name].(map[string]any)
			if !ok {
				problems = append(problems, where+"."+f.name+": in schema.ts but not openapi.yaml")
				continue
			}
			if required[f.name] == f.optional {
				problems = append(problems, fmt.Sprintf("%s.%s: required is %v in openapi.yaml but %v in schema.ts", where, f.name, required[f.name], !f.optional))
			}
			problems = append(problems, compare(where+"."+f.name, prop, f.typ)...)
		}
		for name := range props {
			if !got[name] {
				problems = append(problems, where+"."+name+": in openapi.yaml but not schema.ts")
			}
		}
	default:
		return fail(kind)
	}
	return problems
}

var tsRef = regexp.MustCompile(`^(?:components\["schemas"\]|Schemas)\["(\w+)"\]$`)

type member struct {
	name     string
	optional bool
	typ      string
}

var memberPattern = regexp.MustCompile(`(?s)^\s*("[^"]*"|[\w$]+)(\??):\s*(.*?)\s*$`)

func members(t *testing.T, body string) []member {
	t.Helper()
	ms, err := membersOf(body)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

// membersOf splits the inside of an object type into its members.
func membersOf(body string) ([]member, error) {
	var ms []member
	for _, part := range split(body, ';') {
		m := memberPattern.FindStringSubmatch(part)
		if m == nil {
			return nil, fmt.Errorf("can't read this member of schema.ts: %q", part)
		}
		ms = append(ms, member{name: strings.Trim(m[1], `"`), optional: m[2] == "?", typ: strings.Join(strings.Fields(m[3]), " ")})
	}
	return ms, nil
}

// split cuts s at sep where it isn't inside brackets or a string, dropping empty parts.
func split(s string, sep byte) []string {
	var parts []string
	depth, start, quoted := 0, 0, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			quoted = !quoted
		case quoted:
		case strings.IndexByte("{[(<", c) >= 0:
			depth++
		case strings.IndexByte("}])>", c) >= 0:
			depth--
		case c == sep && depth == 0:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	parts = append(parts, s[start:])
	return slices.DeleteFunc(parts, func(p string) bool { return strings.TrimSpace(p) == "" })
}

// block returns what's inside the braces that marker opens.
func block(t *testing.T, src, marker string) string {
	t.Helper()
	i := strings.Index(src, marker)
	if i < 0 {
		t.Fatalf("schema.ts has no %q", marker)
	}
	return inner(t, src[i+len(marker)-1:])
}

// inner returns what's inside the braces s starts with.
func inner(t *testing.T, s string) string {
	t.Helper()
	s = strings.TrimSpace(s)
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return s[1:i]
			}
		}
	}
	t.Fatalf("unbalanced braces in schema.ts near %.40q", s)
	return ""
}

var comments = regexp.MustCompile(`(?s:/\*.*?\*/)|(?m:^[ \t]*//[^\n]*)`)

func stripComments(s string) string {
	return comments.ReplaceAllString(s, "")
}
