package definition

import (
	"bytes"
	"embed"
	"fmt"
	"path"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// The published Open Factory Spec v0.2.0 schemas, unchanged
// (schemas/ofs-0.2.0/SOURCE.md), and the schema of our x-homelab values.
//
//go:embed schemas/ofs-0.2.0/*.json schemas/homelab-extensions.schema.json
var schemaFiles embed.FS

const (
	ofsBase     = "https://open-factory-spec.invalid/0.2.0/"
	homelabBase = "https://homelab.invalid/factory/"
)

// The schema each kind of file is validated against.
const (
	schemaFactory    = "factory.schema.json"
	schemaWorker     = "worker.schema.json"
	schemaRunner     = "runner.schema.json"
	schemaAutomation = "automation.schema.json"
	schemaWebhook    = "webhook.schema.json"
	schemaScorer     = "scorer.schema.json"
	schemaImport     = "import.schema.json"
	schemaSuite      = "benchmark-suite.schema.json"
	schemaTask       = "benchmark-task.schema.json"
)

type schemaSet struct {
	ofs     map[string]*jsonschema.Schema
	homelab map[string]*jsonschema.Schema // by $defs name
}

var (
	schemasOnce sync.Once
	schemas     *schemaSet
	schemasErr  error
)

func loadSchemas() (*schemaSet, error) {
	schemasOnce.Do(func() { schemas, schemasErr = compileSchemas() })
	return schemas, schemasErr
}

func compileSchemas() (*schemaSet, error) {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	entries, err := schemaFiles.ReadDir("schemas/ofs-0.2.0")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if path.Ext(e.Name()) != ".json" {
			continue
		}
		doc, err := readSchema("schemas/ofs-0.2.0/" + e.Name())
		if err != nil {
			return nil, err
		}
		if err := c.AddResource(ofsBase+e.Name(), doc); err != nil {
			return nil, err
		}
		names = append(names, e.Name())
	}
	doc, err := readSchema("schemas/homelab-extensions.schema.json")
	if err != nil {
		return nil, err
	}
	if err := c.AddResource(homelabBase+"extensions.schema.json", doc); err != nil {
		return nil, err
	}

	s := &schemaSet{ofs: map[string]*jsonschema.Schema{}, homelab: map[string]*jsonschema.Schema{}}
	for _, n := range names {
		if s.ofs[n], err = c.Compile(ofsBase + n); err != nil {
			return nil, fmt.Errorf("compile %s: %w", n, err)
		}
	}
	for _, d := range []string{hlRunner, hlWorker, hlStage, hlEdge, hlAutomation} {
		if s.homelab[d], err = c.Compile(homelabBase + "extensions.schema.json#/$defs/" + d); err != nil {
			return nil, fmt.Errorf("compile x-homelab %s: %w", d, err)
		}
	}
	return s, nil
}

func readSchema(name string) (any, error) {
	data, err := schemaFiles.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return jsonschema.UnmarshalJSON(bytes.NewReader(data))
}

// validationMessage flattens a schema validation error into its leaf causes,
// one per line, each with its location in the document.
func validationMessage(err error) string {
	ve, ok := err.(*jsonschema.ValidationError)
	if !ok {
		return err.Error()
	}
	var leaves []string
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			loc := "/" + joinPointer(e.InstanceLocation)
			leaves = append(leaves, fmt.Sprintf("at %s: %s", loc, e.ErrorKind.LocalizedString(printer)))
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	out := ""
	for i, l := range leaves {
		if i > 0 {
			out += "; "
		}
		out += l
	}
	return out
}

func joinPointer(p []string) string {
	out := ""
	for i, s := range p {
		if i > 0 {
			out += "/"
		}
		out += s
	}
	return out
}

var printer = message.NewPrinter(language.English)
