package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/feedback"
	"gopkg.in/yaml.v3"
)

// LocalOverrideFile is the untracked companion to .lerd.yaml. Keys set here win
// over the committed file, so a temporary worktree can pin a domain, isolate its
// database or switch PHP without that choice ending up in the repo. Git-ignore it.
const LocalOverrideFile = ".lerd.local.yaml"

// setLocalOverride sets key in dir's local override file, creating the file
// when missing and keeping every other key, comment and ordering as it was.
func setLocalOverride(dir, key string, val *yaml.Node) error {
	root, err := loadMapping(LocalOverridePath(dir))
	if err != nil {
		return err
	}
	if root == nil {
		root = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	setMappingValue(root, key, val)
	return writeLocalMapping(dir, root)
}

// setLocalOverrideField sets one string field of the section key in dir's local
// override file, leaving the section's other fields alone. A nil value removes
// the field, and the section with it once nothing is left.
func setLocalOverrideField(dir, key, field string, value *string) error {
	if value == nil {
		return setLocalOverrideFieldNode(dir, key, field, nil)
	}
	return setLocalOverrideFieldNode(dir, key, field, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: *value})
}

// setLocalOverrideFieldNode is setLocalOverrideField for any YAML value.
func setLocalOverrideFieldNode(dir, key, field string, value *yaml.Node) error {
	root, err := loadMapping(LocalOverridePath(dir))
	if err != nil {
		return err
	}
	if root == nil {
		if value == nil {
			return nil
		}
		root = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	section := mappingValue(root, key)
	if section == nil || section.Kind != yaml.MappingNode {
		section = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		setMappingValue(root, key, section)
	}
	if value == nil {
		deleteMappingKey(section, field)
	} else {
		setMappingValue(section, field, value)
	}
	if len(section.Content) == 0 {
		deleteMappingKey(root, key)
	}
	return writeLocalMapping(dir, root)
}

// setLocalOverrideNested sets the value at path in dir's local override file,
// making the mappings on the way. A nil value removes it, and each mapping it
// leaves empty, as setLocalOverrideFieldNode does one level down.
func setLocalOverrideNested(dir string, value *yaml.Node, path ...string) error {
	root, err := loadMapping(LocalOverridePath(dir))
	if err != nil {
		return err
	}
	if root == nil {
		if value == nil {
			return nil
		}
		root = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	setNested(root, value, path)
	return writeLocalMapping(dir, root)
}

// writeLocalMapping writes root as dir's local override file.
func writeLocalMapping(dir string, root *yaml.Node) error {
	// An emptied file reads back as {}, a flow mapping, which would put every
	// key written into it in braces.
	root.Style &^= yaml.FlowStyle
	data, err := yaml.Marshal(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{root}})
	if err != nil {
		return err
	}
	return replaceLocalOverride(dir, data)
}

func setNested(m, value *yaml.Node, path []string) {
	if len(path) == 1 {
		if value == nil {
			deleteMappingKey(m, path[0])
		} else {
			setMappingValue(m, path[0], value)
		}
		return
	}
	child := mappingValue(m, path[0])
	if child == nil || child.Kind != yaml.MappingNode {
		if value == nil {
			return
		}
		child = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		setMappingValue(m, path[0], child)
	}
	setNested(child, value, path[1:])
	if len(child.Content) == 0 {
		deleteMappingKey(m, path[0])
	}
}

// replaceLocalOverride replaces dir's local override file atomically, keeping
// the mode of the file it replaces so a locked-down one stays private.
func replaceLocalOverride(dir string, data []byte) error {
	path := LocalOverridePath(dir)
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	return writeFileAtomic(path, data, mode)
}

// LocalOverridePath returns the path of dir's local override file, whether or
// not it exists.
func LocalOverridePath(dir string) string {
	return filepath.Join(dir, LocalOverrideFile)
}

// LocalOverrideKeys returns the top-level keys the local override file sets, in
// alphabetical order, or nil when the file is absent.
func LocalOverrideKeys(dir string) ([]string, error) {
	root, err := loadMapping(LocalOverridePath(dir))
	if err != nil || root == nil {
		return nil, err
	}
	keys := make([]string, 0, len(root.Content)/2)
	for i := 0; i+1 < len(root.Content); i += 2 {
		keys = append(keys, root.Content[i].Value)
	}
	sort.Strings(keys)
	return keys, nil
}

// loadMapping parses path as a YAML mapping. A missing file and an empty
// document both return (nil, nil); anything that isn't a mapping is an error,
// since a caller can only merge keys.
func loadMapping(path string) (*yaml.Node, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: must be a mapping of settings, got %s", path, nodeKindName(root.Kind))
	}
	return root, nil
}

func nodeKindName(k yaml.Kind) string {
	switch k {
	case yaml.SequenceNode:
		return "a list"
	case yaml.ScalarNode:
		return "a single value"
	default:
		return "something else"
	}
}

func mappingValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func setMappingValue(m *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, val)
}

func deleteMappingKey(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

// keepIgnoredInstances writes back each instance .lerd.yaml declares that
// LoadProjectConfig ignored as invalid, so a save made for any other change
// never deletes an entry the user has yet to fix.
func keepIgnoredInstances(dir string, out *yaml.Node) error {
	base, err := loadMapping(filepath.Join(dir, ".lerd.yaml"))
	if err != nil {
		return err
	}
	declared := mappingValue(base, "instances")
	if declared == nil || declared.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(declared.Content); i += 2 {
		name, node := declared.Content[i].Value, declared.Content[i+1]
		var inst InstanceConfig
		if node.Decode(&inst) == nil && validateInstance(name, inst) == nil {
			continue
		}
		saved := mappingValue(out, "instances")
		if saved == nil {
			saved = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setMappingValue(out, "instances", saved)
		}
		if mappingValue(saved, name) == nil {
			setMappingValue(saved, name, node)
		}
	}
	return nil
}

// projectRootKeys are the keys a project's root declares, which a root that is
// also its entry app's directory keeps through every save of the app's config.
var projectRootKeys = []string{"project", "domain", "apps"}

// keepProjectRootKeys writes back, ahead of the app's own keys, the project
// keys dir's .lerd.yaml declares, which ProjectConfig does not read.
func keepProjectRootKeys(dir string, out *yaml.Node) error {
	base, err := loadMapping(filepath.Join(dir, ".lerd.yaml"))
	if err != nil {
		return err
	}
	var head []*yaml.Node
	for _, key := range projectRootKeys {
		if v := mappingValue(base, key); v != nil {
			deleteMappingKey(out, key)
			head = append(head, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
		}
	}
	out.Content = append(head, out.Content...)
	return nil
}

// restoreLocalOverrides rewrites out, the mapping about to be written to
// .lerd.yaml, so every key the local override file owns keeps the committed
// file's own value (or stays absent). Without it the first save from any code
// path would bake the temporary override into the repo.
func restoreLocalOverrides(dir string, out *yaml.Node) error {
	local, err := loadMapping(LocalOverridePath(dir))
	if err != nil || local == nil {
		return err
	}
	base, err := loadMapping(filepath.Join(dir, ".lerd.yaml"))
	if err != nil {
		return err
	}

	var overridden []string
	for i := 0; i+1 < len(local.Content); i += 2 {
		key := local.Content[i].Value
		saved := mappingValue(out, key)
		// Instances merge field by field at every level on load, so the local
		// file's own values are put back one by one, however deep.
		if key == "instances" && local.Content[i+1].Kind == yaml.MappingNode {
			if saved == nil || saved.Kind != yaml.MappingNode {
				saved = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			}
			for _, f := range restoreLocalTree(saved, mappingValue(base, key), local.Content[i+1]) {
				overridden = append(overridden, key+"."+f)
			}
			if len(saved.Content) == 0 {
				deleteMappingKey(out, key)
			} else {
				setMappingValue(out, key, saved)
			}
			continue
		}
		// A section merges field by field on load, so only the fields the
		// local file sets are its own; the rest still belong in .lerd.yaml.
		if saved != nil && saved.Kind == yaml.MappingNode && local.Content[i+1].Kind == yaml.MappingNode {
			for _, f := range restoreLocalFields(saved, mappingValue(base, key), local.Content[i+1]) {
				overridden = append(overridden, key+"."+f)
			}
			if len(saved.Content) == 0 {
				deleteMappingKey(out, key)
			}
			continue
		}
		if saved != nil && !sameNode(saved, local.Content[i+1]) {
			overridden = append(overridden, key)
		}
		if kept := mappingValue(base, key); kept != nil {
			setMappingValue(out, key, kept)
		} else {
			deleteMappingKey(out, key)
		}
	}
	if len(overridden) > 0 {
		sort.Strings(overridden)
		warnLocalOverride(overridden)
	}
	return nil
}

// restoreLocalFields puts each field the local section sets back to its
// committed value in saved (or drops it), returning the fields whose saved
// value the local file would have swallowed.
func restoreLocalFields(saved, base, local *yaml.Node) []string {
	var overridden []string
	for i := 0; i+1 < len(local.Content); i += 2 {
		field := local.Content[i].Value
		if v := mappingValue(saved, field); v != nil && !sameNode(v, local.Content[i+1]) {
			overridden = append(overridden, field)
		}
		if kept := mappingValue(base, field); kept != nil {
			setMappingValue(saved, field, kept)
		} else {
			deleteMappingKey(saved, field)
		}
	}
	return overridden
}

// restoreLocalTree is restoreLocalFields at every depth: a mapping the local
// file sets is restored field by field, and one the save dropped stays dropped.
func restoreLocalTree(saved, base, local *yaml.Node) []string {
	var overridden []string
	for i := 0; i+1 < len(local.Content); i += 2 {
		field, lv := local.Content[i].Value, local.Content[i+1]
		sv, bv := mappingValue(saved, field), mappingValue(base, field)
		if lv.Kind == yaml.MappingNode && (sv == nil || sv.Kind == yaml.MappingNode) {
			if sv == nil {
				// The save dropped it, so nothing of it is put back.
				continue
			}
			for _, f := range restoreLocalTree(sv, bv, lv) {
				overridden = append(overridden, field+"."+f)
			}
			if len(sv.Content) == 0 && bv == nil {
				deleteMappingKey(saved, field)
			}
			continue
		}
		if sv != nil && !sameNode(sv, lv) {
			overridden = append(overridden, field)
		}
		if bv != nil {
			setMappingValue(saved, field, bv)
		} else {
			deleteMappingKey(saved, field)
		}
	}
	return overridden
}

// sameNode compares two YAML values structurally, which is enough to tell an
// ordinary save (the value came from the local file in the first place) from a
// change the local file is about to swallow.
func sameNode(a, b *yaml.Node) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind != b.Kind || a.Value != b.Value || len(a.Content) != len(b.Content) {
		return false
	}
	for i := range a.Content {
		if !sameNode(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}

func warnLocalOverride(keys []string) {
	feedback.Warn("%s sets %s and keeps winning, so the new value was not saved. Change it there instead.",
		LocalOverrideFile, strings.Join(keys, ", "))
}

// LocalOverrideOwns reports whether dir's local override file sets key. A
// command that is about to change that key should ask first and refuse, rather
// than doing the work and warning afterwards that it did not stick: the local
// file wins on the next read either way, so a change that "took" only until the
// next link leaves the project moving between two values on its own.
func LocalOverrideOwns(dir, key string) (bool, error) {
	keys, err := LocalOverrideKeys(dir)
	if err != nil {
		return false, err
	}
	for _, k := range keys {
		if k == key {
			return true, nil
		}
	}
	return false, nil
}

// LocalOverrideRefusal is the answer a command gives when the key it was asked
// to change belongs to the local override file. It names the file to edit
// instead, in the same shape as the other refusals that write nothing.
func LocalOverrideRefusal(key string) error {
	return fmt.Errorf(
		"%s sets %s, and it wins over the committed config, so changing it here would not stick — set it in %s instead",
		LocalOverrideFile, key, LocalOverrideFile,
	)
}

// LocalOwnsCustomWorker reports whether .lerd.local.yaml defines the custom
// worker. A save to .lerd.yaml puts such an entry back, so it is edited there.
func LocalOwnsCustomWorker(dir, name string) bool {
	local, err := loadMapping(LocalOverridePath(dir))
	if err != nil {
		return false
	}
	return mappingValue(mappingValue(local, "custom_workers"), name) != nil
}
