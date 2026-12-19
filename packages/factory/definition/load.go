package definition

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// fileKind is what a path in the tree holds.
type fileKind int

const (
	kindOther fileKind = iota
	kindIgnored
	kindFactory
	kindWorker
	kindRunner
	kindAutomation
	kindUnsupported
)

// file is one parsed definition file.
type file struct {
	path string
	name string // the resource name its path gives it
	// doc is nil when the file failed to parse or validate; it is then
	// reported, and skipped by resolution.
	doc  map[string]any
	node *yaml.Node
	body string
}

// namePattern is what worker, runner and automation names may be: they become
// task queue names, sandbox names and identity paths.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// rootIgnored are files at the tree's root that are not part of the
// definition: its README and the flake outputs that check it.
var rootIgnored = map[string]bool{"README.md": true, "outputs.nix": true}

// errorList collects problems, each tied to a file.
type errorList []error

func (e *errorList) add(file, format string, args ...any) {
	*e = append(*e, fmt.Errorf("%s: %s", file, fmt.Sprintf(format, args...)))
}

func (e errorList) err() error {
	if len(e) == 0 {
		return nil
	}
	return errors.Join(e...)
}

// tree is a definition tree read from a file system.
type tree struct {
	fsys        fs.FS
	factory     *file
	workers     map[string]*file
	runners     map[string]*file
	automations map[string]*file
	// others are files of no known kind: prompt files if a stage names them.
	others map[string]bool
}

// readTree reads and classifies every file, parses the definition files and
// validates each against its schema. Unsupported files are reported.
func readTree(fsys fs.FS, errs *errorList) (*tree, error) {
	s, err := loadSchemas()
	if err != nil {
		return nil, err
	}
	t := &tree{
		fsys:        fsys,
		workers:     map[string]*file{},
		runners:     map[string]*file{},
		automations: map[string]*file{},
		others:      map[string]bool{},
	}
	var paths []string
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			errs.add(p, "symlinks are not allowed in a factory tree")
		case d.IsDir():
		case !d.Type().IsRegular():
			errs.add(p, "not a regular file")
		default:
			paths = append(paths, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)

	for _, p := range paths {
		kind, name, schema, why := classify(p)
		switch kind {
		case kindIgnored:
			continue
		case kindOther:
			t.others[p] = true
			continue
		case kindUnsupported:
			errs.add(p, "%s", why)
			if schema != "" {
				// Validate anyway, so the report says everything wrong.
				parseFile(fsys, p, schema, s, errs)
			}
			continue
		}
		f := parseFile(fsys, p, schema, s, errs)
		f.name = name
		if f.doc != nil && !checkHomelabKeys(f, kind, s, errs) {
			f.doc = nil
		}
		switch kind {
		case kindFactory:
			t.factory = f
		case kindWorker:
			t.workers[name] = f
		case kindRunner:
			t.runners[name] = f
		case kindAutomation:
			t.automations[name] = f
		}
	}
	if t.factory == nil && !hasPath(paths, "factory.yaml") {
		errs.add("factory.yaml", "missing: a factory tree needs exactly one factory.yaml at its root")
	}
	return t, nil
}

func hasPath(paths []string, p string) bool {
	i := sort.SearchStrings(paths, p)
	return i < len(paths) && paths[i] == p
}

// classify says what a path holds and, for definition files, the resource
// name and schema. For unsupported paths it says why.
func classify(p string) (kind fileKind, name, schema, why string) {
	parts := strings.Split(p, "/")
	for _, part := range parts {
		if strings.HasPrefix(part, "@") {
			return kindUnsupported, "", "", "shared-component overrides (@<alias> paths) are not supported: the factory has no imports"
		}
	}
	switch {
	case len(parts) == 1 && p == "factory.yaml":
		return kindFactory, "", schemaFactory, ""
	case len(parts) == 1 && rootIgnored[p]:
		return kindIgnored, "", "", ""
	case parts[0] == "workers" && len(parts) == 3 && parts[2] == "worker.md":
		return kindWorker, parts[1], schemaWorker, ""
	case parts[0] == "workers" && len(parts) > 3 && parts[2] == "skills":
		return kindUnsupported, "", "", "skills are not supported yet"
	case parts[0] == "runners" && len(parts) == 2 && path.Ext(p) == ".yaml":
		return kindRunner, strings.TrimSuffix(parts[1], ".yaml"), schemaRunner, ""
	case parts[0] == "automations" && len(parts) == 3 && parts[2] == "automation.md":
		return kindAutomation, parts[1], schemaAutomation, ""
	case parts[0] == "imports":
		if len(parts) == 2 && (path.Ext(p) == ".yaml" || path.Ext(p) == ".yml") {
			return kindUnsupported, "", schemaImport, "imports are not supported"
		}
		return kindUnsupported, "", "", "imports are not supported"
	case parts[0] == "skills":
		return kindUnsupported, "", "", "skills are not supported yet"
	case parts[0] == "webhooks":
		if len(parts) == 2 && path.Ext(p) == ".yaml" {
			return kindUnsupported, "", schemaWebhook, "custom webhooks are not supported; runs start from Forgejo events and schedules"
		}
		return kindUnsupported, "", "", "custom webhooks are not supported"
	case parts[0] == "scorers":
		if len(parts) == 3 && parts[2] == "scorer.md" {
			return kindUnsupported, "", schemaScorer, "scorers are not supported yet"
		}
		return kindUnsupported, "", "", "scorers are not supported yet"
	case parts[0] == "benchmarks":
		switch {
		case len(parts) == 3 && parts[2] == "suite.yaml":
			return kindUnsupported, "", schemaSuite, "benchmarks are not supported"
		case len(parts) == 4 && parts[2] == "tasks" && path.Ext(p) == ".yaml":
			return kindUnsupported, "", schemaTask, "benchmarks are not supported"
		}
		return kindUnsupported, "", "", "benchmarks are not supported"
	case parts[0] == "routers":
		return kindUnsupported, "", "", "model routers are not supported"
	}
	return kindOther, "", "", ""
}

// parseFile reads, parses and schema-validates one definition file. After
// reporting a problem it returns the file with a nil doc.
func parseFile(fsys fs.FS, p, schema string, s *schemaSet, errs *errorList) *file {
	f := &file{path: p}
	data, err := fs.ReadFile(fsys, p)
	if err != nil {
		errs.add(p, "%v", err)
		return f
	}
	yamlData := data
	if path.Ext(p) == ".md" {
		front, body, err := splitFrontmatter(data)
		if err != nil {
			errs.add(p, "%v", err)
			return f
		}
		yamlData, f.body = front, string(body)
	}
	node, err := parseYAML(yamlData)
	if err != nil {
		errs.add(p, "%v", err)
		return f
	}
	v, err := toJSONValue(node)
	if err != nil {
		errs.add(p, "%v", err)
		return f
	}
	if err := s.ofs[schema].Validate(v); err != nil {
		errs.add(p, "does not match the Open Factory Spec 0.2.0 schema %s: %s", schema, validationMessage(err))
		return f
	}
	f.node, f.doc = node, v.(map[string]any)
	return f
}

// Where x-homelab may appear, and the definition its value is checked
// against.
const (
	hlRunner     = "runner"
	hlWorker     = "worker"
	hlStage      = "stage"
	hlEdge       = "edge"
	hlAutomation = "automation"
)

// checkHomelabKeys finds every x-homelab key in f, rejects those in places
// the machinery does not read, and validates the rest. It reports whether
// all were valid.
func checkHomelabKeys(f *file, kind fileKind, s *schemaSet, errs *errorList) bool {
	ok := true
	var walk func(v any, at []string)
	walk = func(v any, at []string) {
		switch v := v.(type) {
		case map[string]any:
			for k, c := range v {
				p := append(append([]string{}, at...), k)
				if k == "x-homelab" {
					def := homelabPlace(kind, p)
					if def == "" {
						errs.add(f.path, "x-homelab at /%s: not a place the factory reads x-homelab", joinPointer(p))
						ok = false
						continue
					}
					if err := s.homelab[def].Validate(c); err != nil {
						errs.add(f.path, "x-homelab at /%s: %s", joinPointer(p), validationMessage(err))
						ok = false
					}
					continue
				}
				walk(c, p)
			}
		case []any:
			for i, c := range v {
				walk(c, append(append([]string{}, at...), fmt.Sprint(i)))
			}
		}
	}
	walk(f.doc, nil)
	return ok
}

// homelabPlace says which x-homelab definition applies at pointer p (ending
// in x-homelab) of a file of the given kind, or "" if none does.
func homelabPlace(kind fileKind, p []string) string {
	switch kind {
	case kindRunner:
		if len(p) == 1 {
			return hlRunner
		}
	case kindWorker:
		if len(p) == 1 {
			return hlWorker
		}
	case kindAutomation:
		if len(p) == 1 {
			return hlAutomation
		}
	case kindFactory:
		if len(p) < 2 || p[0] != "blueprint" {
			return ""
		}
		return scopePlace(p[1:])
	}
	return ""
}

// scopePlace classifies a pointer relative to a scope (the blueprint or a
// nested stage).
func scopePlace(p []string) string {
	isIndex := func(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }
	switch {
	case len(p) == 4 && p[0] == "start" && p[1] == "to" && isIndex(p[2]) && p[3] == "x-homelab":
		return hlEdge
	case len(p) >= 3 && p[0] == "stages":
		rest := p[2:]
		switch {
		case len(rest) == 1 && rest[0] == "x-homelab":
			return hlStage
		case len(rest) == 3 && rest[0] == "to" && isIndex(rest[1]) && rest[2] == "x-homelab":
			return hlEdge
		default:
			return scopePlace(rest)
		}
	}
	return ""
}
