package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/zclconf/go-cty/cty"

	schemafunc "squadron/config/functions"
	"squadron/config/runtimevars"
	"squadron/internal/paths"
)

type declarationFile struct {
	path      string
	variables []Variable
	packets   []*hcl.Block
	parseErr  error
}
type declarationPacket struct {
	root, source   string
	referencedVars []string
}

// LoadVariableDeclarations classifies a proposed snapshot without publishing
// it. Packet directories remain opaque, including malformed HCL in them.
// Values in the supplied snapshot are used only to resolve public packet paths.
func LoadVariableDeclarations(path string, values map[string]runtimevars.Value) ([]Variable, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	root := path
	var files []string
	if !info.IsDir() {
		files = append(files, path)
		root = filepath.Dir(path)
	} else {
		err = filepath.WalkDir(path, func(current string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() && current != path && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".hcl") {
				files = append(files, current)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	parser := hclparse.NewParser()
	records := make([]declarationFile, 0, len(files))
	provisional := make(map[string][]Variable)
	for _, path := range files {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		record := declarationFile{path: absolute}
		file, diags := parser.ParseHCLFile(path)
		if diags.HasErrors() {
			record.parseErr = fmt.Errorf("parse configuration: %w", diags)
			records = append(records, record)
			continue
		}
		content, _, diags := file.Body.PartialContent(&hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{
			{Type: "variable", LabelNames: []string{"name"}}, {Type: "packet", LabelNames: []string{"name"}},
		}})
		if diags.HasErrors() {
			record.parseErr = fmt.Errorf("parse configuration blocks: %w", diags)
			records = append(records, record)
			continue
		}
		for _, block := range content.Blocks {
			if block.Type == "packet" {
				record.packets = append(record.packets, block)
				continue
			}
			variable := Variable{Name: block.Labels[0]}
			if d := gohcl.DecodeBody(block.Body, nil, &variable); d.HasErrors() {
				record.parseErr = fmt.Errorf("parse variable declaration %q: %w", variable.Name, d)
				break
			}
			record.variables = append(record.variables, variable)
			provisional[variable.Name] = append(provisional[variable.Name], variable)
		}
		records = append(records, record)
	}
	public := make(map[string]cty.Value)
	for name, declarations := range provisional {
		// Ambiguous declarations are never used to determine a packet boundary.
		if len(declarations) != 1 || declarations[0].Secret {
			continue
		}
		value, exists := values[name]
		if exists {
			if !value.Secret {
				public[name] = cty.StringVal(value.Value)
			}
			continue
		}
		public[name] = cty.StringVal(declarations[0].Default)
	}
	funcs := schemafunc.SchemaFunctions()
	funcs["load"] = schemafunc.MakeLoadFunc(root)
	eval := &hcl.EvalContext{Variables: map[string]cty.Value{"vars": cty.ObjectVal(public)}, Functions: funcs}
	var candidates []declarationPacket
	for _, record := range records {
		for _, block := range record.packets {
			body, _, d := block.Body.PartialContent(&hcl.BodySchema{Attributes: []hcl.AttributeSchema{{Name: "path", Required: true}}})
			if d.HasErrors() {
				return nil, fmt.Errorf("parse packet path: %w", d)
			}
			var referencedVars []string
			for _, traversal := range body.Attributes["path"].Expr.Variables() {
				if traversal.RootName() != "vars" {
					continue
				}
				if len(traversal) < 2 {
					return nil, fmt.Errorf("packet path must use a named public variable")
				}
				switch part := traversal[1].(type) {
				case hcl.TraverseAttr:
					referencedVars = append(referencedVars, part.Name)
				case hcl.TraverseIndex:
					if part.Key.Type() != cty.String || !part.Key.IsKnown() || part.Key.IsNull() {
						return nil, fmt.Errorf("packet path must use a named public variable")
					}
					referencedVars = append(referencedVars, part.Key.AsString())
				default:
					return nil, fmt.Errorf("packet path must use a named public variable")
				}
			}
			value, d := body.Attributes["path"].Expr.Value(eval)
			if d.HasErrors() || value.Type() != cty.String || !value.IsKnown() || value.IsNull() {
				return nil, fmt.Errorf("packet path cannot be resolved from public variables")
			}
			resolved, err := paths.ResolveConfigPath(root, filepath.Dir(record.path), value.AsString())
			if err != nil {
				return nil, fmt.Errorf("resolve packet path: %w", err)
			}
			candidates = append(candidates, declarationPacket{root: resolved, source: record.path, referencedVars: referencedVars})
		}
	}
	var packetRoots []string
	for i, candidate := range candidates {
		inside := false
		for j, other := range candidates {
			if i != j && paths.IsInside(other.root, candidate.source, false) {
				inside = true
				break
			}
		}
		if !inside {
			packetRoots = append(packetRoots, candidate.root)
		}
	}
	outsidePacket := func(path string) bool {
		for _, packetRoot := range packetRoots {
			if paths.IsInside(packetRoot, path, false) {
				return false
			}
		}
		return true
	}
	externalVariables := make(map[string]bool)
	for _, record := range records {
		if outsidePacket(record.path) {
			for _, variable := range record.variables {
				externalVariables[variable.Name] = true
			}
		}
	}
	for _, candidate := range candidates {
		if !outsidePacket(candidate.source) {
			continue
		}
		for _, name := range candidate.referencedVars {
			if !externalVariables[name] {
				return nil, fmt.Errorf("packet path references a variable declared inside a packet")
			}
		}
	}

	var variables []Variable
	for _, record := range records {
		inside := false
		for _, packetRoot := range packetRoots {
			if paths.IsInside(packetRoot, record.path, false) {
				inside = true
				break
			}
		}
		if record.parseErr != nil {
			if inside {
				continue
			}
			return nil, record.parseErr
		}
		for _, variable := range record.variables {
			// A packet cannot grant public access, but a secret declaration is
			// retained conservatively if a loader ever sees it.
			if !inside || variable.Secret {
				variables = append(variables, variable)
			}
		}
	}
	return variables, nil
}
