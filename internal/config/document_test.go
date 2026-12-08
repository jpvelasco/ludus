package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// issue861Config mirrors the report in #861: camelCase keys, comments, and a
// mixed-case aws.tags block that must survive an edit untouched.
const issue861Config = `# Ludus config
aws:
  accountId: "123456789012"
  ecrRepository: ludus-server
  tags:
    project: x
    ManagedBy: y # owner tag
gamelift:
  containerGroupName: ludus-container-group
container:
  tag: latest
`

func writeDocFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ludus.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func mustLoadDocument(t *testing.T, path string) *Document {
	t.Helper()
	doc, _, err := LoadDocument(path)
	if err != nil {
		t.Fatalf("LoadDocument() error: %v", err)
	}
	return doc
}

func saveAndRead(t *testing.T, doc *Document, path string) string {
	t.Helper()
	if err := doc.Save(path); err != nil {
		t.Fatalf("Save() error: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestDocument_SetChangesOnlyTheTargetKey(t *testing.T) {
	path := writeDocFile(t, issue861Config)
	doc := mustLoadDocument(t, path)

	doc.Set("container.tag", "some-tag")

	want := strings.Replace(issue861Config, "tag: latest", "tag: some-tag", 1)
	if got := saveAndRead(t, doc, path); got != want {
		t.Errorf("round trip changed more than container.tag:\n got:\n%s\nwant:\n%s", got, want)
	}
}

func TestDocument_Set(t *testing.T) {
	tests := []struct {
		name   string
		before string
		key    string
		val    any
		want   string
	}{
		{
			name:   "existing key matches case-insensitively and keeps its case",
			before: "gamelift:\n  instanceType: c6g.large\n",
			key:    "gamelift.instancetype",
			val:    "c7g.large",
			want:   "gamelift:\n  instanceType: c7g.large\n",
		},
		{
			name:   "new nested key uses the typed case",
			before: "engine:\n  version: \"5.7\"\n",
			key:    "gamelift.fleetName",
			val:    "fleet",
			want:   "engine:\n  version: \"5.7\"\ngamelift:\n  fleetName: fleet\n",
		},
		{
			name:   "new sibling key is appended in order",
			before: "game:\n  projectName: Lyra\n",
			key:    "game.serverMap",
			val:    "L_Expanse",
			want:   "game:\n  projectName: Lyra\n  serverMap: L_Expanse\n",
		},
		{
			name:   "scalar replaced by a nested path",
			before: "ddc: none\n",
			key:    "ddc.mode",
			val:    "zen",
			want:   "ddc:\n  mode: zen\n",
		},
		{
			name:   "line comment on the replaced value survives",
			before: "engine:\n  maxJobs: 0 # 0 = auto\n",
			key:    "engine.maxJobs",
			val:    4,
			want:   "engine:\n  maxJobs: 4 # 0 = auto\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeDocFile(t, tt.before)
			doc := mustLoadDocument(t, path)

			doc.Set(tt.key, tt.val)

			if got := saveAndRead(t, doc, path); got != tt.want {
				t.Errorf("Set(%q, %v):\n got:\n%s\nwant:\n%s", tt.key, tt.val, got, tt.want)
			}
		})
	}
}

func TestDocument_SetScalarTypes(t *testing.T) {
	tests := []struct {
		name string
		val  any
		want string
	}{
		{"bool", true, "k: true\n"},
		{"int", 7777, "k: 7777\n"},
		{"float", 5.8, "k: 5.8\n"},
		{"plain string", "c6g.large", "k: c6g.large\n"},
		{"string that looks numeric stays a string", "5.8.0", "k: 5.8.0\n"},
		{"string needing quotes", "a: b", "k: 'a: b'\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ludus.yaml")
			doc := mustLoadDocument(t, path)

			doc.Set("k", tt.val)

			if got := saveAndRead(t, doc, path); got != tt.want {
				t.Errorf("Set(k, %#v) wrote %q, want %q", tt.val, got, tt.want)
			}
		})
	}
}

func TestDocument_GetAndIsSet(t *testing.T) {
	doc := mustLoadDocument(t, writeDocFile(t, issue861Config))

	tests := []struct {
		key     string
		want    any
		wantSet bool
	}{
		{"aws.accountId", "123456789012", true},
		{"aws.accountid", "123456789012", true},
		{"AWS.Tags.managedby", "y", true},
		{"gamelift.containerGroupName", "ludus-container-group", true},
		{"aws.missing", nil, false},
		{"missing.nested", nil, false},
		{"aws.accountId.deeper", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := doc.IsSet(tt.key); got != tt.wantSet {
				t.Errorf("IsSet(%q) = %v, want %v", tt.key, got, tt.wantSet)
			}
			got, err := doc.Get(tt.key)
			if err != nil || got != tt.want {
				t.Errorf("Get(%q) = %v, %v; want %v, nil", tt.key, got, err, tt.want)
			}
		})
	}
}

func TestDocument_GetDecodeError(t *testing.T) {
	doc := mustLoadDocument(t, writeDocFile(t, "tags:\n  a: 1\n  a: 2\n"))

	if _, err := doc.Get("tags"); err == nil || !strings.Contains(err.Error(), "decoding tags") {
		t.Errorf("Get(tags) error = %v, want a wrapped decode failure for the duplicate key", err)
	}
}

func TestDocument_GetDecodesTypedValues(t *testing.T) {
	doc := mustLoadDocument(t, writeDocFile(t, "n: 4\nb: true\nf: 1.5\n"))

	tests := []struct {
		key  string
		want any
	}{{"n", 4}, {"b", true}, {"f", 1.5}}
	for _, tt := range tests {
		if got, err := doc.Get(tt.key); err != nil || got != tt.want {
			t.Errorf("Get(%q) = %#v, %v; want %#v, nil", tt.key, got, err, tt.want)
		}
	}
}

func TestDocument_PreservesIndentStyle(t *testing.T) {
	tests := []struct {
		name   string
		before string
		want   string
	}{
		{"two spaces", "a:\n  b: 1\n", "a:\n  b: 1\n  c: 2\n"},
		{"four spaces", "a:\n    b: 1\n", "a:\n    b: 1\n    c: 2\n"},
		{"no nesting defaults to two", "x: 1\n", "x: 1\na:\n  c: 2\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeDocFile(t, tt.before)
			doc := mustLoadDocument(t, path)

			doc.Set("a.c", 2)

			if got := saveAndRead(t, doc, path); got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func TestLoadDocument_MissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")

	doc, exists, err := LoadDocument(path)
	if err != nil {
		t.Fatalf("LoadDocument() error: %v", err)
	}
	if exists {
		t.Error("exists = true, want false for a missing file")
	}
	if doc == nil {
		t.Fatal("document = nil, want a usable empty document")
	}

	doc.Set("ddc.mode", "zen")
	if got := saveAndRead(t, doc, path); got != "ddc:\n  mode: zen\n" {
		t.Errorf("saved config = %q, want a fresh file", got)
	}
}

func TestLoadDocument_EmptyFile(t *testing.T) {
	path := writeDocFile(t, "")

	doc, exists, err := LoadDocument(path)
	if err != nil || !exists {
		t.Fatalf("LoadDocument() = exists %v, err %v; want an existing empty document", exists, err)
	}

	doc.Set("engine.version", "5.7")
	if got := saveAndRead(t, doc, path); got != "engine:\n  version: \"5.7\"\n" {
		t.Errorf("saved config = %q", got)
	}
}

// TestLoadDocument_Unreadable pins the blank-document-alongside-error
// contract: the confirmed-overwrite path in setup writes a fresh document
// from the returned instance.
func TestLoadDocument_Unreadable(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{"malformed yaml", "engine:\n  version: [5.8\n"},
		{"top level is not a mapping", "- a\n- b\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeDocFile(t, tt.content)

			doc, exists, err := LoadDocument(path)
			if err == nil || !strings.Contains(err.Error(), "reading "+path) {
				t.Fatalf("LoadDocument() error = %v, want a wrapped read failure", err)
			}
			if exists {
				t.Error("exists = true, want false for an unreadable file")
			}

			doc.Set("ddc.mode", "none")
			if got := saveAndRead(t, doc, path); got != "ddc:\n  mode: none\n" {
				t.Errorf("rewritten config = %q, want the fresh document", got)
			}
		})
	}
}

func TestDocument_SaveError(t *testing.T) {
	doc := mustLoadDocument(t, filepath.Join(t.TempDir(), "ludus.yaml"))
	doc.Set("ddc.mode", "zen")

	unwritable := filepath.Join(t.TempDir(), "missing", "ludus.yaml")
	err := doc.Save(unwritable)
	if err == nil || !strings.Contains(err.Error(), "writing "+unwritable) {
		t.Errorf("Save() error = %v, want a wrapped write failure", err)
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Save() error = %v, want it to wrap the cause", err)
	}
}

// TestDocument_RoundTripLoadsThroughConfig proves the edited file still loads
// with the exact tag keys the user wrote.
func TestDocument_RoundTripLoadsThroughConfig(t *testing.T) {
	path := writeDocFile(t, issue861Config)
	doc := mustLoadDocument(t, path)
	doc.Set("container.tag", "some-tag")
	if err := doc.Save(path); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.AWS.Tags["ManagedBy"] != "y" {
		t.Errorf("aws.tags = %v, want ManagedBy preserved", cfg.AWS.Tags)
	}
	if cfg.Container.Tag != "some-tag" {
		t.Errorf("container.tag = %q, want some-tag", cfg.Container.Tag)
	}
}
