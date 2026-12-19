package definition

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Resolve reads the factory tree in fsys (rooted at the directory holding
// factory.yaml) and resolves it into one Factory. Every problem found is
// returned, joined, each prefixed by the file it is in. Images are resolved
// only when opts.Images is set.
func Resolve(ctx context.Context, fsys fs.FS, opts Options) (*Factory, error) {
	d := DefaultDefaults()
	if opts.Defaults != nil {
		d = *opts.Defaults
	}
	var errs errorList
	t, err := readTree(fsys, &errs)
	if err != nil {
		return nil, err
	}
	if t.factory == nil || t.factory.doc == nil {
		return nil, errs.err()
	}
	r := &resolver{t: t, d: d, opts: opts, errs: &errs, usedPrompts: map[string]bool{}}
	f := r.resolve()
	if err := errs.err(); err != nil {
		return nil, err
	}
	if opts.Images != nil {
		for _, name := range sortedKeys(f.Runners) {
			rn := f.Runners[name]
			if rn.Image == nil {
				continue
			}
			ref, err := opts.Images.ResolveImage(ctx, *rn.Image)
			if err != nil {
				return nil, fmt.Errorf("runner %s: image %s: %w", name, rn.Image.Installable, err)
			}
			rn.Image.Ref = ref
		}
	}
	return f, nil
}

type resolver struct {
	t           *tree
	d           Defaults
	opts        Options
	errs        *errorList
	usedPrompts map[string]bool
}

func (r *resolver) resolve() *Factory {
	fy := r.t.factory
	doc := fy.doc
	f := &Factory{
		FlakeRef:    r.opts.FlakeRef,
		Name:        str(doc, "name"),
		Description: str(doc, "description"),
		Workers:     map[string]*Worker{},
		Runners:     map[string]*Runner{},
		Automations: map[string]*Automation{},
	}
	if f.FlakeRef == "" {
		f.FlakeRef = "."
	}

	rejectKeys(r.errs, fy.path, doc, map[string]string{
		"extends":        "shared settings (extends) are not supported: the factory has no imports",
		"agentDefaults":  "agentDefaults is deprecated; use workerDefaults",
		"hooks":          "hooks are not supported",
		"secrets":        "secrets are not supported: sandboxes hold no credentials",
		"mcpServers":     "MCP servers are not supported",
		"networkPolicy":  "networkPolicy is not supported: each runner kind sets its own network",
		"cloudProviders": "cloudProviders are not supported",
		"integrations":   "integrations are not supported",
		"scorerDefaults": "scorers are not supported yet",
	})
	r.resolveRepository(f, doc)

	wd, _ := doc["workerDefaults"].(map[string]any)
	rejectKeys(r.errs, fy.path, wd, map[string]string{
		"hooks":      "workerDefaults.hooks: hooks are not supported",
		"secrets":    "workerDefaults.secrets: secrets are not supported: sandboxes hold no credentials",
		"mcpServers": "workerDefaults.mcpServers: MCP servers are not supported",
	})

	for _, name := range sortedKeys(r.t.runners) {
		if rn := r.resolveRunner(name, r.t.runners[name]); rn != nil {
			f.Runners[name] = rn
		}
	}
	for _, name := range sortedKeys(r.t.workers) {
		if w := r.resolveWorker(name, r.t.workers[name], wd, f); w != nil {
			f.Workers[name] = w
		}
	}
	for _, name := range sortedKeys(f.Workers) {
		if f.Workers[name].Role == "foreman" {
			if f.Foreman != "" {
				r.errs.add("workers/"+name+"/worker.md", "a second foreman (%s is one): a factory has exactly one", f.Foreman)
				continue
			}
			f.Foreman = name
		}
	}
	if f.Foreman == "" && len(r.t.workers) > 0 && len(f.Workers) == len(r.t.workers) {
		r.errs.add("workers", "no worker has workerRole: foreman; a factory needs exactly one")
	}
	if len(r.t.workers) == 0 {
		r.errs.add("workers", "no workers: a factory needs at least one, the foreman")
	}

	bp, ok := doc["blueprint"].(map[string]any)
	switch {
	case !ok:
		r.errs.add(fy.path, "blueprint: missing; the factory runs only blueprint-driven runs")
	case has(bp, "extends"):
		r.errs.add(fy.path, "blueprint.extends: shared blueprints are not supported: the factory has no imports")
	default:
		f.Blueprint = r.resolveBlueprint(f, bp, child(fy.node, "blueprint"))
	}

	for _, name := range sortedKeys(r.t.automations) {
		if a := r.resolveAutomation(name, r.t.automations[name], f); a != nil {
			f.Automations[name] = a
		}
	}

	for _, p := range sortedKeys(r.t.others) {
		if !r.usedPrompts[p] {
			if strings.HasPrefix(p, "stages/") {
				r.errs.add(p, "no stage uses this prompt file")
			} else {
				r.errs.add(p, "not part of an Open Factory Spec tree, and no stage uses it as a prompt file")
			}
		}
	}
	return f
}

func (r *resolver) resolveRepository(f *Factory, doc map[string]any) {
	p := r.t.factory.path
	forges := list(doc, "codeForges")
	repos := list(doc, "repositories")
	if len(repos) != 1 {
		r.errs.add(p, "repositories: the factory works on exactly one repository, found %d", len(repos))
		return
	}
	repo := repos[0].(map[string]any)
	f.Repository = Repository{Owner: str(repo, "owner"), Name: str(repo, "name")}
	switch {
	case has(repo, "codeForge"):
		f.CodeForge = str(repo, "codeForge")
	case len(forges) == 1:
		f.CodeForge = forges[0].(string)
	case len(forges) > 1:
		r.errs.add(p, "repositories: every repository must declare codeForge when codeForges lists more than one")
	}
	if f.CodeForge != "forgejo" {
		r.errs.add(p, "the repository's code forge must be forgejo, the only forge the machinery talks to (got %q)", f.CodeForge)
	}
}

func (r *resolver) resolveRunner(name string, rf *file) *Runner {
	if rf.doc == nil {
		return nil
	}
	p := rf.path
	if !namePattern.MatchString(name) {
		r.errs.add(p, "runner name %q must match %s", name, namePattern)
		return nil
	}
	doc := rf.doc
	rejectKeys(r.errs, p, doc, map[string]string{
		"extends":       "extends: shared runners are not supported: the factory has no imports",
		"setupCommands": "setupCommands are not supported: what a stage needs belongs in the runner's image",
	})
	if caps, ok := doc["capabilities"].(map[string]any); ok && caps["computerUse"] == true {
		r.errs.add(p, "capabilities.computerUse is not supported")
	}
	plat, _ := doc["platform"].(map[string]any)
	if os := str(plat, "os"); os != "" && os != "linux" {
		r.errs.add(p, "platform.os %s: only Linux runners are supported", os)
		return nil
	}
	arch := str(plat, "arch")
	if arch == "" {
		arch = r.d.Arch
	}
	if arch != r.d.Arch {
		r.errs.add(p, "platform.arch %s: only %s runners are supported", arch, r.d.Arch)
	}
	linux, _ := plat["linux"].(map[string]any)
	if has(linux, "registryCredentialSecretName") {
		r.errs.add(p, "platform.linux.registryCredentialSecretName is not supported: images come from the homelab registry")
	}
	hl, ok := doc["x-homelab"].(map[string]any)
	if !ok {
		r.errs.add(p, "x-homelab: missing; it says what kind of runner this is (openshell or microvm)")
		return nil
	}
	rn := &Runner{
		Name:        name,
		Description: str(doc, "description"),
		Kind:        RunnerKind(str(hl, "kind")),
		Queue:       r.d.QueuePrefix + name,
		Arch:        arch,
	}
	if shape, ok := doc["instanceShape"].(map[string]any); ok {
		rn.InstanceShape = &InstanceShape{VCPUs: num(shape, "vcpus"), MemoryGB: num(shape, "memoryGb")}
	}
	switch rn.Kind {
	case RunnerOpenShell:
		pkg := str(hl["image"].(map[string]any), "package")
		if r.opts.KnownPackages != nil && !contains(r.opts.KnownPackages, pkg) {
			r.errs.add(p, "x-homelab.image.package %s: the flake has no packages.%s.%s", pkg, r.d.System, pkg)
		}
		rn.Image = &Image{
			Name:        str(linux, "dockerImage"),
			Package:     pkg,
			Installable: fmt.Sprintf("%s#packages.%s.%s", r.opts.flakeRef(), r.d.System, pkg),
		}
	case RunnerMicroVM:
		for _, h := range list(hl, "hosts") {
			rn.Hosts = append(rn.Hosts, h.(string))
		}
	}
	return rn
}

func (o Options) flakeRef() string {
	if o.FlakeRef == "" {
		return "."
	}
	return o.FlakeRef
}

func (r *resolver) resolveWorker(name string, wf *file, wd map[string]any, f *Factory) *Worker {
	if wf.doc == nil {
		return nil
	}
	p := wf.path
	if !namePattern.MatchString(name) {
		r.errs.add(p, "worker name %q must match %s", name, namePattern)
		return nil
	}
	doc := wf.doc
	rejectKeys(r.errs, p, doc, map[string]string{
		"extends":       "extends: shared workers are not supported: the factory has no imports",
		"hooks":         "hooks are not supported",
		"secrets":       "secrets are not supported: sandboxes hold no credentials",
		"mcpServers":    "MCP servers are not supported",
		"networkPolicy": "networkPolicy is not supported: each runner kind sets its own network",
	})
	if has(doc, "spawnableBy") {
		r.errs.add(p, "spawnableBy must not be declared: the blueprint decides which workers run which stages")
	}
	r.checkRequiredRepos(p, doc, f)
	hl, _ := doc["x-homelab"].(map[string]any)
	w := &Worker{
		Name:         name,
		Description:  str(doc, "description"),
		Role:         str(doc, "workerRole"),
		Machinery:    Machinery(str(hl, "machinery")),
		FreshSandbox: hl["freshSandbox"] == true,
		Prompt:       strings.TrimSpace(wf.body),
	}
	if w.Role == "" {
		w.Role = "custom"
	}

	// The runner: the worker's, else workerDefaults'.
	runner := str(wd, "runner")
	if has(doc, "runner") && doc["runner"] != nil {
		runner = str(doc, "runner")
	}

	if w.Machinery != "" {
		if w.Role == "foreman" {
			r.errs.add(p, "the foreman cannot be a machinery action")
		}
		if has(doc, "model") || has(doc, "harness") {
			r.errs.add(p, "a machinery action runs no agent, so it takes no model or harness")
		}
		if w.Prompt != "" {
			r.errs.add(p, "a machinery action runs no agent, so its body must be empty")
		}
		switch w.Machinery {
		case MachineryVerify, MachineryBuildMain:
			w.Runner = runner
			if rn, ok := f.Runners[runner]; ok && rn.Kind != RunnerMicroVM {
				r.errs.add(p, "machinery %s builds with Nix, so it needs a microvm runner, not %s (%s)", w.Machinery, runner, rn.Kind)
			}
		case MachineryLand:
			// Runs in the machinery itself.
		}
	} else {
		w.Runner = runner
		r.resolveHarness(p, w, doc, wd)
	}
	if w.Runner != "" {
		if _, ok := f.Runners[w.Runner]; !ok {
			if _, exists := r.t.runners[w.Runner]; !exists {
				r.errs.add(p, "runner %s: no runners/%s.yaml", w.Runner, w.Runner)
			}
		}
	} else if w.Machinery != MachineryLand {
		r.errs.add(p, "no runner: set one here or in workerDefaults")
	}
	if w.FreshSandbox {
		if rn, ok := f.Runners[w.Runner]; ok && rn.Kind != RunnerOpenShell {
			r.errs.add(p, "x-homelab.freshSandbox applies to openshell runners only (%s is %s)", w.Runner, rn.Kind)
		}
	}
	return w
}

// resolveHarness applies the model/harness cascade: workerDefaults, then the
// worker. model selects a model on the default harness; harness fields
// override field by field.
func (r *resolver) resolveHarness(p string, w *Worker, doc, wd map[string]any) {
	w.Harness = r.d.Harness
	apply := func(where string, m map[string]any) {
		if v, ok := m["model"]; ok && v != nil {
			w.Harness, w.Model, w.ReasoningLevel = r.d.Harness, v.(string), ""
		}
		h, ok := m["harness"].(map[string]any)
		if !ok {
			return
		}
		if v, ok := h["type"]; ok && v != nil {
			w.Harness = v.(string)
		}
		if v, ok := h["model"]; ok && v != nil {
			w.Model = v.(string)
		}
		if v, ok := h["reasoningLevel"]; ok {
			w.ReasoningLevel, _ = v.(string)
		}
		if v, ok := h["auth"]; ok && v != nil {
			r.errs.add(where, "harness.auth is not supported: each role gets its litellm key from the machinery")
		}
	}
	apply(r.t.factory.path+" (workerDefaults)", wd)
	apply(p, doc)
	if w.Harness != r.d.Harness {
		r.errs.add(p, "harness %s: only %s is supported", w.Harness, r.d.Harness)
	}
	switch {
	case w.Model == "":
		r.errs.add(p, "no model: name a litellm alias (%s<role>) here or in workerDefaults", r.d.ModelPrefix)
	case strings.HasPrefix(w.Model, "router:"):
		r.errs.add(p, "model %s: model routers are not supported", w.Model)
	case !strings.HasPrefix(w.Model, r.d.ModelPrefix):
		r.errs.add(p, "model %s: must be a factory litellm alias (%s<role>), which has its own key and budget", w.Model, r.d.ModelPrefix)
	}
}

func (r *resolver) checkRequiredRepos(p string, doc map[string]any, f *Factory) {
	for _, it := range list(doc, "requiredRepos") {
		rr := it.(map[string]any)
		if str(rr, "owner") != f.Repository.Owner || str(rr, "name") != f.Repository.Name {
			r.errs.add(p, "requiredRepos: %s/%s is not the factory's repository", str(rr, "owner"), str(rr, "name"))
		}
	}
}

func (r *resolver) resolveBlueprint(f *Factory, bp map[string]any, node *yaml.Node) *Scope {
	p := r.t.factory.path
	root := str(bp, "worker")
	if f.Foreman != "" && root != f.Foreman {
		r.errs.add(p, "blueprint.worker %s: the root scope must be driven by the foreman, %s", root, f.Foreman)
	}
	seen := map[string]string{}
	s := r.resolveScope(f, "blueprint", bp, node, root, nil, seen)
	return s
}

// resolveScope resolves one scope. ancestors are the workers driving the
// enclosing nested scopes; seen maps stage names to where they are defined.
func (r *resolver) resolveScope(f *Factory, at string, sc map[string]any, node *yaml.Node, worker string, ancestors []string, seen map[string]string) *Scope {
	p := r.t.factory.path
	s := &Scope{Worker: worker}
	if wk, ok := f.Workers[worker]; ok && wk.Machinery != "" {
		r.errs.add(p, "%s: worker %s is a machinery action and cannot drive a scope", at, worker)
	} else if !ok {
		if _, exists := r.t.workers[worker]; !exists {
			r.errs.add(p, "%s: worker %s: no workers/%s/worker.md", at, worker, worker)
		}
	}

	stagesNode := child(node, "stages")
	stagesDoc, _ := sc["stages"].(map[string]any)
	names := orderedKeys(stagesNode)
	siblings := map[string]bool{}
	for _, n := range names {
		siblings[n] = true
	}

	start, _ := sc["start"].(map[string]any)
	s.Start = r.edges(at+".start.to", start["to"], siblings, false)

	for _, name := range names {
		sat := at + ".stages." + name
		if prev, dup := seen[name]; dup {
			r.errs.add(p, "%s: stage name %s is already used at %s; stage names are unique across the blueprint", sat, name, prev)
		}
		seen[name] = sat
		sd := stagesDoc[name].(map[string]any)
		sn := child(stagesNode, name)
		st := &Stage{
			Name:        name,
			DisplayName: str(sd, "displayName"),
			Description: str(sd, "description"),
			Worker:      str(sd, "worker"),
			Inputs:      str(sd, "inputs"),
			Outputs:     str(sd, "outputs"),
		}
		if has(sd, "extends") {
			r.errs.add(p, "%s.extends: imported scopes are not supported: the factory has no imports", sat)
			continue
		}
		st.Inline = st.Worker == worker
		wk, known := f.Workers[st.Worker]
		if !known {
			if _, exists := r.t.workers[st.Worker]; !exists {
				r.errs.add(p, "%s.worker %s: no workers/%s/worker.md", sat, st.Worker, st.Worker)
			}
		}
		hl, _ := sd["x-homelab"].(map[string]any)

		if has(sd, "stages") {
			// A nested scope, driven by the stage's worker.
			if st.Worker == f.Foreman {
				r.errs.add(p, "%s: the foreman cannot drive a nested scope", sat)
			}
			if contains(ancestors, st.Worker) || st.Worker == worker {
				r.errs.add(p, "%s: worker %s already drives an enclosing scope; scope containment must be acyclic", sat, st.Worker)
			}
			if has(hl, "timeCeiling") {
				r.errs.add(p, "%s: x-homelab.timeCeiling applies to leaf stages only", sat)
			}
			st.Scope = r.resolveScope(f, sat, sd, sn, st.Worker, append(append([]string{}, ancestors...), worker), seen)
		} else {
			if len(ancestors) > 0 && st.Worker == f.Foreman {
				r.errs.add(p, "%s: the foreman cannot be staffed inside a nested scope", sat)
			}
			st.Prompt, st.PromptFile = r.prompt(sat, sd["prompt"])
			st.TimeCeiling = r.timeCeiling(sat, hl, wk, f)
		}
		st.VisitCap = r.d.VisitCap
		if v, ok := hl["visitCap"]; ok {
			st.VisitCap = jsonInt(v)
		}

		gatesDoc, _ := sd["gates"].(map[string]any)
		for _, g := range orderedKeys(child(sn, "gates")) {
			gd := gatesDoc[g].(map[string]any)
			st.Gates = append(st.Gates, Gate{Name: g, When: str(gd, "when"), Prompt: str(gd, "prompt"), Outputs: str(gd, "outputs")})
		}
		st.To = r.edges(sat+".to", sd["to"], siblings, true)
		s.Stages = append(s.Stages, st)
	}
	r.checkReachesEnd(at, s)
	return s
}

// edges resolves a to: value (a stage name, or a list of {stage, when}).
// Targets must be siblings, or end where allowEnd.
func (r *resolver) edges(at string, v any, siblings map[string]bool, allowEnd bool) []Edge {
	p := r.t.factory.path
	var out []Edge
	switch v := v.(type) {
	case string:
		out = []Edge{{Stage: v}}
	case []any:
		for _, it := range v {
			e := it.(map[string]any)
			hl, _ := e["x-homelab"].(map[string]any)
			out = append(out, Edge{Stage: str(e, "stage"), When: str(e, "when"), ResetBranch: hl["resetBranch"] == true})
		}
	}
	for _, e := range out {
		switch {
		case e.Stage == End && !allowEnd:
			r.errs.add(p, "%s: a scope cannot start at end", at)
		case e.Stage == End:
			if e.ResetBranch {
				r.errs.add(p, "%s: x-homelab.resetBranch on an edge to end does nothing", at)
			}
		case !siblings[e.Stage]:
			r.errs.add(p, "%s: %s is not a stage of this scope", at, e.Stage)
		}
	}
	return out
}

// checkReachesEnd checks that end is reachable from the scope's start.
func (r *resolver) checkReachesEnd(at string, s *Scope) {
	byName := map[string]*Stage{}
	for _, st := range s.Stages {
		byName[st.Name] = st
	}
	visited := map[string]bool{}
	queue := []string{}
	for _, e := range s.Start {
		queue = append(queue, e.Stage)
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if n == End {
			return
		}
		st, ok := byName[n]
		if !ok || visited[n] {
			continue
		}
		visited[n] = true
		for _, e := range st.To {
			queue = append(queue, e.Stage)
		}
	}
	r.errs.add(r.t.factory.path, "%s: end is not reachable from start", at)
}

// prompt resolves a stage prompt: inline text, or {file: <path>} read from
// the tree.
func (r *resolver) prompt(at string, v any) (text, file string) {
	p := r.t.factory.path
	switch v := v.(type) {
	case string:
		return v, ""
	case map[string]any:
		file = str(v, "file")
		clean := path.Clean(file)
		if path.IsAbs(file) || clean != file || clean == ".." || strings.HasPrefix(clean, "../") {
			r.errs.add(p, "%s.prompt.file %s: must be a clean path inside the factory tree", at, file)
			return "", file
		}
		if !r.t.others[clean] {
			if _, err := fs.Stat(r.t.fsys, clean); err != nil {
				r.errs.add(p, "%s.prompt.file %s: no such file", at, file)
			} else {
				r.errs.add(p, "%s.prompt.file %s: not a prompt file", at, file)
			}
			return "", file
		}
		r.usedPrompts[clean] = true
		data, err := fs.ReadFile(r.t.fsys, clean)
		if err != nil {
			r.errs.add(p, "%s.prompt.file %s: %v", at, file, err)
			return "", file
		}
		text = strings.TrimSpace(strings.ReplaceAll(string(data), "\r\n", "\n"))
		if text == "" {
			r.errs.add(clean, "the prompt file is empty")
		}
		return text, file
	}
	return "", ""
}

func (r *resolver) timeCeiling(at string, hl map[string]any, w *Worker, f *Factory) Duration {
	return Duration(r.timeCeilingDuration(at, hl, w, f))
}

func (r *resolver) timeCeilingDuration(at string, hl map[string]any, w *Worker, f *Factory) time.Duration {
	var def time.Duration
	if w != nil {
		if rn, ok := f.Runners[w.Runner]; ok {
			def = r.d.TimeCeiling[rn.Kind]
		} else if w.Machinery == MachineryLand {
			def = r.d.MachineryTimeCeiling
		}
	}
	v, ok := hl["timeCeiling"].(string)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		r.errs.add(r.t.factory.path, "%s.x-homelab.timeCeiling %q: not a duration", at, v)
		return def
	}
	return d
}

func (r *resolver) resolveAutomation(name string, af *file, f *Factory) *Automation {
	if af.doc == nil {
		return nil
	}
	p := af.path
	if !namePattern.MatchString(name) {
		r.errs.add(p, "automation name %q must match %s", name, namePattern)
		return nil
	}
	doc := af.doc
	reason := "is not supported on automations: set it on the worker"
	rejectKeys(r.errs, p, doc, map[string]string{
		"extends":       "extends: shared automations are not supported: the factory has no imports",
		"model":         "model " + reason,
		"harness":       "harness " + reason,
		"runner":        "runner " + reason,
		"secrets":       "secrets are not supported: sandboxes hold no credentials",
		"mcpServers":    "MCP servers are not supported",
		"requiredRepos": "requiredRepos " + reason,
	})
	hl, _ := doc["x-homelab"].(map[string]any)
	a := &Automation{
		Name:        name,
		DisplayName: str(doc, "displayName"),
		Enabled:     doc["enabled"] != false,
		Worker:      str(doc, "worker"),
		Stage:       str(doc, "stage"),
		Priority:    r.d.Priority,
		Prompt:      strings.TrimSpace(af.body),
	}
	if v, ok := hl["priority"]; ok {
		a.Priority = jsonInt(v)
	}
	switch {
	case a.Stage != "":
		if f.Blueprint != nil && f.StageByName(a.Stage) == nil {
			r.errs.add(p, "stage %s: no such blueprint stage", a.Stage)
		}
	default:
		if a.Worker == "" {
			a.Worker = f.Foreman
		}
		if _, ok := f.Workers[a.Worker]; !ok {
			if _, exists := r.t.workers[a.Worker]; !exists {
				r.errs.add(p, "worker %s: no workers/%s/worker.md", a.Worker, a.Worker)
			}
		}
	}
	unnamed := 0
	for i, it := range list(doc, "triggers") {
		tr := it.(map[string]any)
		t := Trigger{Provider: str(tr, "provider"), Event: str(tr, "event")}
		filter, _ := tr["filter"].(map[string]any)
		at := fmt.Sprintf("triggers[%d]", i)
		switch {
		case t.Provider == "schedule" && t.Event == "cron_fired":
			sch := tr["schedule"].(map[string]any)
			t.Cron = strings.TrimSpace(str(sch, "cron"))
			t.ScheduleName = str(sch, "name")
			if t.ScheduleName == "" {
				unnamed++
			}
			if len(filter) > 0 {
				r.errs.add(p, "%s.filter: schedule triggers take no filter", at)
			}
		case t.Provider == "forgejo" && (t.Event == "issue_opened" || t.Event == "issue_labeled"):
			for k, v := range filter {
				in, _ := v.(map[string]any)
				labels, _ := in["in"].([]any)
				if k != "labels" || len(in) != 1 || labels == nil {
					r.errs.add(p, "%s.filter: only labels: {in: [...]} is supported", at)
					continue
				}
				for _, l := range labels {
					s, ok := l.(string)
					if !ok || s == "" {
						r.errs.add(p, "%s.filter.labels.in: labels are non-empty strings", at)
						continue
					}
					t.Labels = append(t.Labels, s)
				}
			}
		default:
			r.errs.add(p, "%s: trigger %s/%s is not supported (supported: schedule/cron_fired, forgejo/issue_opened, forgejo/issue_labeled)", at, t.Provider, t.Event)
		}
		a.Triggers = append(a.Triggers, t)
	}
	if unnamed > 1 {
		r.errs.add(p, "at most one schedule may omit its name")
	}
	return a
}

// rejectKeys reports every key of m that has an entry in why.
func rejectKeys(errs *errorList, file string, m map[string]any, why map[string]string) {
	for _, k := range sortedKeys(why) {
		if _, ok := m[k]; ok {
			errs.add(file, "%s", why[k])
		}
	}
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func has(m map[string]any, k string) bool {
	_, ok := m[k]
	return ok
}

func list(m map[string]any, k string) []any {
	l, _ := m[k].([]any)
	return l
}

func num(m map[string]any, k string) int { return jsonInt(m[k]) }

func jsonInt(v any) int {
	n, _ := v.(json.Number)
	i, _ := n.Int64()
	return int(i)
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// child returns the value node of key k in mapping node n, or nil.
func child(n *yaml.Node, k string) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == k {
			return n.Content[i+1]
		}
	}
	return nil
}

// orderedKeys returns the keys of mapping node n in document order.
func orderedKeys(n *yaml.Node) []string {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	var keys []string
	for i := 0; i+1 < len(n.Content); i += 2 {
		keys = append(keys, n.Content[i].Value)
	}
	return keys
}
