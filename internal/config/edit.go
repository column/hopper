package config

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"time"

	"go.yaml.in/yaml/v3"
)

// Edit sets the key at path in the config's YAML to value and returns the new
// YAML. It keeps the file's comments and the style of the mappings it passes
// through, and adds the key, and any mapping on the way to it, when the file
// leaves it to its default. value is a bool, an int, a string or a []string; a
// time.Duration is written as Go writes one ("30m"). Edit does not check the
// result: Parse it.
func Edit(data []byte, path []string, value any) ([]byte, error) {
	if len(path) == 0 {
		return nil, errors.New("edit config: no key")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("edit config: %w", err)
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("edit config: the file is not one mapping")
	}
	leaf, err := valueNode(value)
	if err != nil {
		return nil, err
	}
	m := doc.Content[0]
	for i, key := range path {
		if m.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("edit config: %s is not a mapping", joinPath(path[:i]))
		}
		v := lookup(m, key)
		if i == len(path)-1 {
			if v == nil {
				leaf.Style |= m.Style & yaml.FlowStyle
				m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, leaf)
				break
			}
			v.Kind, v.Tag, v.Value, v.Content, v.Alias = leaf.Kind, leaf.Tag, leaf.Value, leaf.Content, nil
			v.Style = leaf.Style | v.Style&yaml.FlowStyle
			break
		}
		if v == nil {
			v = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: m.Style & yaml.FlowStyle}
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
		}
		m = v
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, fmt.Errorf("edit config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("edit config: %w", err)
	}
	return out.Bytes(), nil
}

func lookup(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func valueNode(value any) (*yaml.Node, error) {
	scalar := func(tag, v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: v} }
	switch v := value.(type) {
	case bool:
		return scalar("!!bool", strconv.FormatBool(v)), nil
	case int:
		return scalar("!!int", strconv.Itoa(v)), nil
	case int64:
		return scalar("!!int", strconv.FormatInt(v, 10)), nil
	case time.Duration:
		return scalar("!!str", FormatDuration(v)), nil
	case string:
		n := scalar("!!str", v)
		if needsQuotes(v) {
			n.Style = yaml.DoubleQuotedStyle
		}
		return n, nil
	case []string:
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, s := range v {
			n, _ := valueNode(s)
			seq.Content = append(seq.Content, n)
		}
		return seq, nil
	}
	return nil, fmt.Errorf("edit config: a value is a bool, a number, text or a list of text, not %T", value)
}

// needsQuotes is whether YAML would read the plain text as something other
// than that string, such as a number, a bool or null.
func needsQuotes(s string) bool {
	if s == "" {
		return true
	}
	var back any
	if err := yaml.Unmarshal([]byte(s), &back); err != nil {
		return true
	}
	str, ok := back.(string)
	return !ok || str != s
}

// FormatDuration writes d as a config does: 30m, 1h30m, 5s.
func FormatDuration(d time.Duration) string {
	s := d.String()
	if len(s) > 2 && s[len(s)-2:] == "0s" && d >= time.Minute {
		s = s[:len(s)-2]
	}
	if len(s) > 2 && s[len(s)-2:] == "0m" && d >= time.Hour {
		s = s[:len(s)-2]
	}
	return s
}

func joinPath(path []string) string {
	var b bytes.Buffer
	for i, p := range path {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(p)
	}
	return b.String()
}
