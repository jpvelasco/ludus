package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

// defaultIndent is the indentation used for files that have no nested block
// to infer one from.
const defaultIndent = 2

// Document is a ludus.yaml edited in place. It holds the YAML node tree
// rather than a decoded settings map, so a write changes only the keys that
// were Set: key case, ordering, comments, and indentation of every other
// entry survive. Viper cannot do this because it lowercases every key (#861),
// including the user-chosen keys under aws.tags.
//
// Key lookup is case-insensitive, matching how Viper resolves keys on load;
// a key that already exists keeps the case it was written with.
type Document struct {
	file   *yaml.Node // document node whose only child is the top-level mapping
	indent int
}

func newDocument() *Document {
	root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	return &Document{
		file:   &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{root}},
		indent: defaultIndent,
	}
}

func (d *Document) root() *yaml.Node { return d.file.Content[0] }

// LoadDocument reads the config file at path into a Document. exists reports
// whether the file was present and readable.
//
// A missing file returns an empty document with exists=false; the file is
// created by Save. A file that exists but cannot be parsed returns a blank
// document together with the read error: callers that surface the error
// (config get/set, MCP persistence) treat it as fatal, while setup tolerates
// it after the user confirms an overwrite.
func LoadDocument(path string) (doc *Document, exists bool, err error) {
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		if IsMissingFile(readErr) {
			return newDocument(), false, nil
		}
		return newDocument(), false, fmt.Errorf("reading %s: %w", path, readErr)
	}
	doc, parseErr := parseDocument(data)
	if parseErr != nil {
		return newDocument(), false, fmt.Errorf("reading %s: %w", path, parseErr)
	}
	return doc, true, nil
}

func parseDocument(data []byte) (*Document, error) {
	var parsed yaml.Node
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	if parsed.Kind == 0 { // empty file
		return newDocument(), nil
	}
	if len(parsed.Content) == 0 || parsed.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("top level is not a mapping")
	}
	return &Document{file: &parsed, indent: detectIndent(data)}, nil
}

// detectIndent returns the width of the first indented line, so a rewrite
// keeps the file's existing style instead of reindenting every block.
func detectIndent(data []byte) int {
	for _, line := range strings.Split(string(data), "\n") {
		content := strings.TrimLeft(line, " ")
		if content == "" || strings.HasPrefix(content, "#") {
			continue
		}
		if width := len(line) - len(content); width > 0 {
			return width
		}
	}
	return defaultIndent
}

// Save writes the document to path, creating the file when it does not
// exist. Callers apply in-memory changes only after it succeeds.
func (d *Document) Save(path string) error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(d.indent)
	err := enc.Encode(d.file)
	if err = errors.Join(err, enc.Close()); err == nil {
		err = os.WriteFile(path, buf.Bytes(), 0o644)
	}
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// Set stores a scalar (string, bool, int, or float64) at the dot-notation
// key, creating intermediate mappings as needed. An existing value is replaced
// in place, keeping its comments.
func (d *Document) Set(key string, val any) {
	parts := strings.Split(key, ".")
	m := d.root()
	for _, part := range parts[:len(parts)-1] {
		m = childMapping(m, part)
	}
	put(m, parts[len(parts)-1], scalarNode(val))
}

// IsSet reports whether the dot-notation key exists in the document.
func (d *Document) IsSet(key string) bool {
	return d.find(key) != nil
}

// Get decodes the value at the dot-notation key, or returns nil when the key
// is absent; use IsSet to tell an absent key from an explicit null.
func (d *Document) Get(key string) (any, error) {
	n := d.find(key)
	if n == nil {
		return nil, nil
	}
	var val any
	if err := n.Decode(&val); err != nil {
		return nil, fmt.Errorf("decoding %s: %w", key, err)
	}
	return val, nil
}

func (d *Document) find(key string) *yaml.Node {
	n := d.root()
	for _, part := range strings.Split(key, ".") {
		if n = lookup(n, part); n == nil {
			return nil
		}
	}
	return n
}

// valueIndex returns the index of name's value within mapping m's content, or
// -1 when m is not a mapping or has no such key. Keys match case-insensitively.
func valueIndex(m *yaml.Node, name string) int {
	if m.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if strings.EqualFold(m.Content[i].Value, name) {
			return i + 1
		}
	}
	return -1
}

func lookup(m *yaml.Node, name string) *yaml.Node {
	if i := valueIndex(m, name); i >= 0 {
		return m.Content[i]
	}
	return nil
}

// childMapping returns the mapping stored under name, replacing an absent or
// non-mapping value with a new empty one.
func childMapping(m *yaml.Node, name string) *yaml.Node {
	if child := lookup(m, name); child != nil && child.Kind == yaml.MappingNode {
		return child
	}
	child := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	put(m, name, child)
	return child
}

// put stores val under name in mapping m. A replaced value hands its comments
// to the new one; a new key is appended after the existing entries.
func put(m *yaml.Node, name string, val *yaml.Node) {
	i := valueIndex(m, name)
	if i < 0 {
		key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}
		m.Content = append(m.Content, key, val)
		return
	}
	old := m.Content[i]
	val.HeadComment, val.LineComment, val.FootComment = old.HeadComment, old.LineComment, old.FootComment
	m.Content[i] = val
}

// scalarNode builds a scalar whose tag matches the Go type, so a string such
// as "5.8" is quoted on write rather than read back as a float.
func scalarNode(val any) *yaml.Node {
	tag := "!!str"
	switch val.(type) {
	case bool:
		tag = "!!bool"
	case int:
		tag = "!!int"
	case float64:
		tag = "!!float"
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: fmt.Sprint(val)}
}
