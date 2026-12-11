// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Package features reads packaging/common/features.yaml, the record of which
// features each language package has, and renders it as the "Features by
// language" section of packaging/common/README.md.
//
// A row tied to an otel-config.yaml entry takes each language's value from
// that language's shipped file, so only the languages whose code changes the
// answer are written out. Every other row is written out in full.
package features

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Languages are the language packages, in the order of the table's columns.
var Languages = []Language{
	{ID: "dotnet", Title: ".NET"},
	{ID: "java", Title: "Java"},
	{ID: "nodejs", Title: "Node.js"},
	{ID: "python", Title: "Python"},
	{ID: "ruby", Title: "Ruby"},
}

// Language is one column of the table.
type Language struct {
	ID    string
	Title string
}

// Values with a fixed rendering. Any other value is rendered as written.
const (
	ValueYes     = "yes"
	ValueNo      = "no"
	ValueUnknown = "unknown"
)

// SectionHeading is the README heading whose section Render produces.
const SectionHeading = "## Features by language"

// File is the parsed features.yaml.
type File struct {
	Groups []Group `yaml:"groups"`
}

// Group is one table in the rendered section.
type Group struct {
	Title    string    `yaml:"title"`
	Features []Feature `yaml:"features"`
}

// Feature is one row.
type Feature struct {
	Name string
	// Config, when set, fills in every language the row does not name:
	// yes when that language's otel-config.yaml declares every entry, no when
	// it lacks any of them.
	Config []ConfigEntry
	// All, when set, is the value of every language the row does not name.
	All string
	// Values are the languages the row names, by language ID.
	Values map[string]string
	// Code are the languages whose value the distribution's code decides
	// whatever the otel-config.yaml says. Unlike a value in Values, a value
	// here may equal what the file gives.
	Code map[string]bool
	// Notes are shown under the table, by language ID.
	Notes map[string]string
}

// ConfigEntry locates an entry in an otel-config.yaml file: Path is a
// dot-separated list of mapping keys and list items, and Entry is a key of
// the mapping at Path, or of one of the mappings in the list at Path. It is
// written as path[entry], for example propagator.composite[xray]. A list item
// is named by its index, or by a key it has: readers.0 names the first
// reader, and readers.periodic the first periodic one.
type ConfigEntry struct {
	Path  string
	Entry string
}

func (e ConfigEntry) String() string { return e.Path + "[" + e.Entry + "]" }

var configSyntax = regexp.MustCompile(`^([^\[\]\s]+)\[([^\[\]\s]+)\]$`)

// UnmarshalYAML reads a row: name, then optionally config, all, code and
// notes, and one key per language.
func (f *Feature) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: a feature must be a mapping", n.Line)
	}
	f.Values = map[string]string{}
	f.Code = map[string]bool{}
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, val := n.Content[i].Value, n.Content[i+1]
		if seen[key] {
			return fmt.Errorf("line %d: key %q written twice", n.Content[i].Line, key)
		}
		seen[key] = true
		switch {
		case key == "name":
			f.Name = val.Value
		case key == "all":
			f.All = val.Value
		case key == "config":
			entries, err := parseConfig(val)
			if err != nil {
				return err
			}
			f.Config = entries
		case key == "code":
			var code map[string]string
			if err := val.Decode(&code); err != nil {
				return err
			}
			for id, v := range code {
				if !isLanguage(id) {
					return fmt.Errorf("line %d: code for unknown language %q", val.Line, id)
				}
				if seen[id] {
					return fmt.Errorf("line %d: %s written both on its own and under code", val.Line, id)
				}
				seen[id] = true
				f.Values[id] = v
				f.Code[id] = true
			}
		case key == "notes":
			if err := val.Decode(&f.Notes); err != nil {
				return err
			}
		case isLanguage(key):
			if val.Kind != yaml.ScalarNode {
				return fmt.Errorf("line %d: %s must be a single value", val.Line, key)
			}
			f.Values[key] = val.Value
		default:
			return fmt.Errorf("line %d: unknown key %q", n.Content[i].Line, key)
		}
	}
	return nil
}

// parseConfig reads config as one path[entry] or a list of them.
func parseConfig(val *yaml.Node) ([]ConfigEntry, error) {
	var items []*yaml.Node
	switch val.Kind {
	case yaml.ScalarNode:
		items = []*yaml.Node{val}
	case yaml.SequenceNode:
		items = val.Content
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("line %d: config must be a path[entry] or a list of them", val.Line)
	}
	var entries []ConfigEntry
	for _, item := range items {
		m := configSyntax.FindStringSubmatch(item.Value)
		if item.Kind != yaml.ScalarNode || m == nil {
			return nil, fmt.Errorf("line %d: config %q is not written as path[entry]", item.Line, item.Value)
		}
		entries = append(entries, ConfigEntry{Path: m[1], Entry: m[2]})
	}
	return entries, nil
}

func isLanguage(id string) bool {
	return slices.ContainsFunc(Languages, func(l Language) bool { return l.ID == id })
}

// ConfigReader returns the shipped otel-config.yaml of a language.
type ConfigReader func(language string) ([]byte, error)

// FileConfigs reads each language's otel-config.yaml from
// <commonDir>/<language>/otel-config.yaml.
func FileConfigs(commonDir string) ConfigReader {
	return func(language string) ([]byte, error) {
		return os.ReadFile(commonDir + "/" + language + "/otel-config.yaml")
	}
}

// Load reads and validates a features file.
func Load(path string, configs ConfigReader) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f File
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := f.resolve(configs); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &f, nil
}

// resolve fills in the languages a row does not name, and checks the rows.
func (f *File) resolve(configs ConfigReader) error {
	var errs []error
	// Each file is read once, so a broken one is reported once, alongside the
	// problems in the rows.
	contents := map[string][]byte{}
	for _, l := range Languages {
		content, err := configs(l.ID)
		if err == nil {
			err = yaml.Unmarshal(content, &yaml.Node{})
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s/otel-config.yaml: %w", l.ID, err))
			continue
		}
		contents[l.ID] = content
	}
	names := map[string]bool{}
	for gi := range f.Groups {
		g := &f.Groups[gi]
		if g.Title == "" {
			errs = append(errs, errors.New("a group has no title"))
		}
		for fi := range g.Features {
			feat := &g.Features[fi]
			if feat.Name == "" {
				errs = append(errs, fmt.Errorf("group %q: a feature has no name", g.Title))
				continue
			}
			if names[feat.Name] {
				errs = append(errs, fmt.Errorf("%s: name used twice", feat.Name))
			}
			names[feat.Name] = true
			if feat.Config != nil && feat.All != "" {
				errs = append(errs, fmt.Errorf("%s: set config or all, not both", feat.Name))
			}
			if len(feat.Code) > 0 && feat.Config == nil {
				errs = append(errs, fmt.Errorf("%s: code applies only to a config row", feat.Name))
			}
			for id := range feat.Notes {
				if !isLanguage(id) {
					errs = append(errs, fmt.Errorf("%s: note for unknown language %q", feat.Name, id))
				}
			}
			for _, l := range Languages {
				written, ok := feat.Values[l.ID]
				switch {
				case feat.Config != nil:
					content, readable := contents[l.ID]
					if !readable {
						continue
					}
					fromConfig, err := configValue(content, feat.Config)
					if err != nil {
						errs = append(errs, fmt.Errorf("%s/otel-config.yaml: %w", l.ID, err))
						continue
					}
					if ok && written == fromConfig && !feat.Code[l.ID] {
						errs = append(errs, fmt.Errorf("%s, %s: %q is what the config file already gives; remove the line, "+
							"or move it under code if the distribution's code decides it",
							feat.Name, l.ID, written))
					}
					if !ok {
						feat.Values[l.ID] = fromConfig
					}
				case feat.All != "":
					if ok && written == feat.All {
						errs = append(errs, fmt.Errorf("%s, %s: %q is already the value of all; remove the line",
							feat.Name, l.ID, written))
					}
					if !ok {
						feat.Values[l.ID] = feat.All
					}
				case !ok:
					errs = append(errs, fmt.Errorf("%s: no value for %s (add it, or set all or config)", feat.Name, l.ID))
				}
				if v := feat.Values[l.ID]; v == "" && ok {
					errs = append(errs, fmt.Errorf("%s, %s: empty value", feat.Name, l.ID))
				}
			}
		}
	}
	return errors.Join(errs...)
}

// configValue is yes when the otel-config.yaml content declares every entry,
// and no otherwise.
func configValue(content []byte, entries []ConfigEntry) (string, error) {
	for _, e := range entries {
		declared, err := HasConfigEntry(content, e)
		if err != nil {
			return "", err
		}
		if !declared {
			return ValueNo, nil
		}
	}
	return ValueYes, nil
}

// Render returns the "Features by language" README section, heading
// included, ending in a blank line.
func (f *File) Render() string {
	var b strings.Builder
	b.WriteString(SectionHeading + "\n\n")
	b.WriteString("The tables show what each language package does with its shipped `otel-config.yaml` in effect and no `OTEL_CONFIG_FILE` set.\n")
	b.WriteString("Some features come from that file, and others from the Dash0 distribution or the upstream SDK, so editing the file does not turn every row off.\n")
	b.WriteString("Each language page says which settings its file keeps or replaces.\n")
	b.WriteString("\nIn the tables, ✓ means yes, — means no, and ? means not verified yet.\n")

	for _, g := range f.Groups {
		b.WriteString("\n### " + g.Title + "\n\n")
		b.WriteString("| Feature |")
		for _, l := range Languages {
			b.WriteString(" " + l.Title + " |")
		}
		b.WriteString("\n| --- |")
		for range Languages {
			b.WriteString(" --- |")
		}
		b.WriteString("\n")

		var notes []string
		for _, feat := range g.Features {
			b.WriteString("| " + escapeCell(feat.Name) + " |")
			for _, l := range Languages {
				text := renderValue(feat.Values[l.ID])
				if note := feat.Notes[l.ID]; note != "" {
					notes = append(notes, fmt.Sprintf("%s %s, %s: %s", superscript(len(notes)+1), l.Title, feat.Name, note))
					text += " " + superscript(len(notes))
				}
				b.WriteString(" " + text + " |")
			}
			b.WriteString("\n")
		}
		if len(notes) > 0 {
			b.WriteString("\n")
			for _, n := range notes {
				b.WriteString("- " + n + "\n")
			}
		}
	}
	b.WriteString("\n")
	return b.String()
}

func renderValue(v string) string {
	switch v {
	case ValueYes:
		return "✓"
	case ValueNo:
		return "—"
	case ValueUnknown:
		return "?"
	default:
		return escapeCell(v)
	}
}

// escapeCell escapes the pipes that would otherwise end a table cell. GitHub
// needs the escape inside code spans too.
func escapeCell(s string) string {
	return strings.ReplaceAll(s, "|", `\|`)
}

var superscriptDigits = []rune("⁰¹²³⁴⁵⁶⁷⁸⁹")

func superscript(n int) string {
	var b strings.Builder
	for _, d := range strconv.Itoa(n) {
		b.WriteRune(superscriptDigits[d-'0'])
	}
	return b.String()
}

// Splice replaces the "Features by language" section of readme, from its
// heading up to the next second-level heading or the end of the file, with
// section. It fails when the README has no such section.
func Splice(readme, section string) (string, error) {
	lines := strings.SplitAfter(readme, "\n")
	headings := headingLines(lines)
	start := -1
	for i, line := range lines {
		if headings[i] && strings.TrimRight(line, "\r\n") == SectionHeading {
			start = i
			break
		}
	}
	if start < 0 {
		return "", fmt.Errorf("no %q heading", SectionHeading)
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if headings[i] && strings.HasPrefix(lines[i], "## ") {
			end = i
			break
		}
	}
	tail := strings.Join(lines[end:], "")
	if end == len(lines) {
		section = strings.TrimRight(section, "\n") + "\n"
	}
	return strings.Join(lines[:start], "") + section + tail, nil
}

// headingLines marks the lines that are outside a fenced code block, and so
// can be headings. A fence opens with three or more backticks or tildes,
// indented by up to three spaces or nested in a list item, and closes with a
// fence of the same character.
func headingLines(lines []string) []bool {
	outside := make([]bool, len(lines))
	fence := ""
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		marker := ""
		for _, m := range []string{"```", "~~~"} {
			if strings.HasPrefix(trimmed, m) {
				marker = m
			}
		}
		switch {
		case fence == "" && marker != "":
			fence = marker
		case fence != "" && marker == fence:
			fence = ""
		case fence == "":
			outside[i] = true
		}
	}
	return outside
}

// HasConfigEntry reports whether the otel-config.yaml content declares the
// entry: whether the node at e.Path is a mapping with key e.Entry, or a list
// holding a mapping with that key.
func HasConfigEntry(content []byte, e ConfigEntry) (bool, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(content, &root); err != nil {
		return false, err
	}
	if len(root.Content) == 0 {
		return false, nil
	}
	node := root.Content[0]
	for _, seg := range strings.Split(e.Path, ".") {
		node = child(node, seg)
		if node == nil {
			return false, nil
		}
	}
	switch node.Kind {
	case yaml.MappingNode:
		return child(node, e.Entry) != nil, nil
	case yaml.SequenceNode:
		for _, item := range node.Content {
			if item.Kind == yaml.MappingNode && child(item, e.Entry) != nil {
				return true, nil
			}
		}
	}
	return false, nil
}

func child(n *yaml.Node, seg string) *yaml.Node {
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == seg {
				return n.Content[i+1]
			}
		}
	case yaml.SequenceNode:
		if i, err := strconv.Atoi(seg); err == nil {
			if i >= 0 && i < len(n.Content) {
				return n.Content[i]
			}
			return nil
		}
		// A name picks the first item of the list that is a mapping with that
		// key, so processors.batch finds the batch processor wherever it is.
		for _, item := range n.Content {
			if item.Kind == yaml.MappingNode {
				if v := child(item, seg); v != nil {
					return v
				}
			}
		}
	}
	return nil
}
