package config

import (
	"fmt"
	"io"
	"strings"

	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
	"gopkg.in/yaml.v3"
)

// Patch explicit keys before macro expansion so commands still resolve PORT
// and model macros in the same scope as the original model.
func applyModelYAML(root *yaml.Node, edits map[string]modellibrary.ModelEdit) error {
	models := mappingValue(root, "models")
	if models == nil {
		return nil
	}
	for _, edit := range edits {
		if edit.Advanced != "" {
			if err := detachAliases(root); err != nil {
				return fmt.Errorf("resolving aliases before model edits: %w", err)
			}
			break
		}
	}
	for id, edit := range edits {
		model := mappingValue(models, id)
		if model == nil || edit.Advanced == "" {
			continue
		}
		patch, err := modelPatch(edit.Advanced)
		if err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		if model.Kind != yaml.MappingNode {
			return fmt.Errorf("%s: expected a model mapping", id)
		}
		overlayModel(model, patch)
	}
	return nil
}

// The merged document is serialized again. Copying a Go node alone would
// still leave YAML aliases pointing at the edited anchor on the next decode.
func detachAliases(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode {
		var value any
		if err := node.Decode(&value); err != nil {
			return err
		}
		return node.Encode(value)
	}
	for _, child := range node.Content {
		if err := detachAliases(child); err != nil {
			return err
		}
	}
	return nil
}

func modelPatch(text string) (*yaml.Node, error) {
	var doc yaml.Node
	d := yaml.NewDecoder(strings.NewReader(text))
	if err := d.Decode(&doc); err != nil {
		return nil, err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode || d.Decode(new(yaml.Node)) != io.EOF {
		return nil, fmt.Errorf("provide one YAML mapping of model fields")
	}
	// Skip ModelConfig.UnmarshalYAML, which would otherwise ignore misspelled
	// keys and fill in defaults for fields outside the patch.
	type fields ModelConfig
	strict := yaml.NewDecoder(strings.NewReader(text))
	strict.KnownFields(true)
	if err := strict.Decode(new(fields)); err != nil {
		return nil, err
	}
	return doc.Content[0], nil
}

func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func overlayModel(dst, src *yaml.Node) {
	for i := 0; i < len(src.Content); i += 2 {
		key, value := src.Content[i], src.Content[i+1]
		old := mappingValue(dst, key.Value)
		switch {
		case old == nil:
			dst.Content = append(dst.Content, key, value)
		case old.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode:
			overlayModel(old, value)
		default:
			*old = *value
		}
	}
}

func (c *Config) applyModelEdits(edits map[string]modellibrary.ModelEdit, sources map[string]modelMacroConfig) error {
	for id, e := range edits {
		m, ok := c.Models[id]
		if !ok {
			continue
		}
		if e.Advanced != "" {
			patch, err := modelPatch(e.Advanced)
			if err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
			// Discovered entries do not exist during source merging.
			if _, configured := sources[id]; !configured {
				type fields ModelConfig
				if err := patch.Decode((*fields)(&m)); err != nil {
					return err
				}
			}
			if m.Placement != nil && mappingValue(mappingValue(patch, "placement"), "context") != nil {
				m.Placement.OverrideContext = true
				m.Capabilities.Context = m.Placement.Context
			}
		}
		if e.MTP != "" || e.IKMTP != "" || e.PolyStrataMTP != "" || e.Hybrid != "" || e.RAMMiB != nil || e.ExpertCacheMiB != nil {
			if m.Placement == nil {
				return fmt.Errorf("%s: hybrid settings require placement", id)
			}
			if e.MTP != "" {
				m.Placement.MTP = e.MTP
			}
			if e.IKMTP != "" {
				m.Placement.IKMTP = e.IKMTP
			}
			if e.PolyStrataMTP != "" {
				m.Placement.PolyStrataMTP = e.PolyStrataMTP
			}
			if e.Hybrid != "" {
				m.Placement.Hybrid = e.Hybrid
			}
			if e.RAMMiB != nil {
				m.Placement.RAMMiB = *e.RAMMiB
			}
			if e.ExpertCacheMiB != nil {
				m.Placement.ExpertCacheMiB = e.ExpertCacheMiB
			}
		}
		if e.Context != nil || e.Parallel != nil {
			if m.Placement == nil {
				return fmt.Errorf("%s: context and parallelism require a managed worker", id)
			}
			if e.Context != nil {
				if *e.Context < 1 || *e.Context > 1<<26 {
					return fmt.Errorf("context must be between 1 and 67108864 tokens")
				}
				m.Placement.Context = *e.Context
				m.Placement.OverrideContext = true
				m.Capabilities.Context = *e.Context
			}
			if e.Parallel != nil {
				if *e.Parallel < 1 || *e.Parallel > 1024 {
					return fmt.Errorf("parallelism must be between 1 and 1024")
				}
				m.Placement.Parallel = *e.Parallel
			}
		}
		for _, field := range []struct{ value, dest *int }{
			{e.Concurrency, &m.ConcurrencyLimit}, {e.UnloadTimeout, &m.UnloadTimeout},
			{e.Connect, &m.Timeouts.Connect}, {e.ResponseHeader, &m.Timeouts.ResponseHeader},
			{e.IdleConn, &m.Timeouts.IdleConn}, {e.KeepAlive, &m.Timeouts.KeepAlive},
			{e.TLSHandshake, &m.Timeouts.TLSHandshake}, {e.ExpectContinue, &m.Timeouts.ExpectContinue},
		} {
			if field.value != nil {
				if *field.value < 0 || *field.value > 2147483647 {
					return fmt.Errorf("limits and timeouts must be between 0 and 2147483647")
				}
				*field.dest = *field.value
			}
		}
		m.advancedEdit = e.Advanced != ""
		c.Models[id] = m
	}
	return nil
}
