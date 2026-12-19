package definition

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// base is a small valid tree: a foreman that triages inline, an implementer
// on a microvm runner with a cycle back from verify, and a scheduled
// automation.
func base() map[string]string {
	return map[string]string{
		"README.md":   "not part of the definition\n",
		"outputs.nix": "{ }\n",
		"factory.yaml": `schemaVersion: "0.2.0"
name: test
codeForges: [forgejo]
repositories:
  - owner: o
    name: r
workerDefaults:
  runner: light
blueprint:
  worker: foreman
  start:
    to: triage
  stages:
    triage:
      worker: foreman
      prompt:
        file: stages/triage.md
      to:
        - stage: implement
          when: It is a change.
        - stage: end
          when: It is not.
    implement:
      worker: implementer
      prompt: Make the change.
      gates:
        later:
          prompt: Second gate.
          outputs: ok
        earlier:
          when: Out of time.
          prompt: First gate.
          outputs: ok
      x-homelab:
        timeCeiling: 3h
      to: verify
    verify:
      worker: verifier
      prompt: Build it.
      x-homelab:
        visitCap: 2
      to:
        - stage: implement
          when: It failed.
          x-homelab:
            resetBranch: true
        - stage: end
          when: It passed.
`,
		"stages/triage.md": "Triage the request.\n",
		"runners/light.yaml": `platform:
  linux:
    dockerImage: oci.example/light
x-homelab:
  kind: openshell
  image:
    package: light-image
`,
		"runners/heavy.yaml": `platform:
  os: linux
  linux:
    dockerImage: microvm.invalid/heavy
x-homelab:
  kind: microvm
  hosts: [wabbajack]
`,
		"workers/foreman/worker.md":         "---\nworkerRole: foreman\nmodel: factory-foreman\n---\nYou route.\n",
		"workers/implementer/worker.md":     "---\nworkerRole: implement\nmodel: factory-implementer\nrunner: heavy\n---\nYou implement.\n",
		"workers/verifier/worker.md":        "---\nrunner: heavy\nx-homelab:\n  machinery: verify\n---\n",
		"automations/nightly/automation.md": "---\nenabled: false\ntriggers:\n  - provider: schedule\n    event: cron_fired\n    schedule:\n      cron: \"0 3 * * *\"\n---\nDo the nightly thing.\n",
	}
}

func mapFS(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for p, c := range files {
		m[p] = &fstest.MapFile{Data: []byte(c)}
	}
	return m
}

func resolveFiles(t *testing.T, files map[string]string, opts Options) (*Factory, error) {
	t.Helper()
	return Resolve(context.Background(), mapFS(files), opts)
}

func TestResolveBase(t *testing.T) {
	f, err := resolveFiles(t, base(), Options{FlakeRef: "git+https://forge/o/r?rev=abc"})
	if err != nil {
		t.Fatal(err)
	}
	if f.Foreman != "foreman" || f.CodeForge != "forgejo" || f.Repository != (Repository{"o", "r"}) {
		t.Errorf("factory = %+v", f)
	}

	var names []string
	for _, s := range f.Blueprint.Stages {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, ","); got != "triage,implement,verify" {
		t.Errorf("stage order = %s", got)
	}

	triage := f.StageByName("triage")
	if !triage.Inline || triage.Prompt != "Triage the request." || triage.PromptFile != "stages/triage.md" {
		t.Errorf("triage = %+v", triage)
	}
	if triage.TimeCeiling != Duration(30*time.Minute) || triage.VisitCap != 4 {
		t.Errorf("triage defaults = %v, %d", triage.TimeCeiling, triage.VisitCap)
	}

	impl := f.StageByName("implement")
	if impl.Inline || impl.TimeCeiling != Duration(3*time.Hour) {
		t.Errorf("implement = %+v", impl)
	}
	if len(impl.Gates) != 2 || impl.Gates[0].Name != "later" || impl.Gates[1].Name != "earlier" || impl.Gates[1].When != "Out of time." {
		t.Errorf("gates (in written order) = %+v", impl.Gates)
	}
	if len(impl.To) != 1 || impl.To[0] != (Edge{Stage: "verify"}) {
		t.Errorf("implement.to = %+v", impl.To)
	}

	verify := f.StageByName("verify")
	if verify.VisitCap != 2 || verify.TimeCeiling != Duration(2*time.Hour) {
		t.Errorf("verify = %+v", verify)
	}
	if !verify.To[0].ResetBranch || verify.To[1].ResetBranch || verify.To[1].Stage != End {
		t.Errorf("verify.to = %+v", verify.To)
	}

	fm := f.Workers["foreman"]
	if fm.Harness != "pi" || fm.Model != "factory-foreman" || fm.Runner != "light" || fm.Prompt != "You route." {
		t.Errorf("foreman = %+v", fm)
	}
	v := f.Workers["verifier"]
	if v.Machinery != MachineryVerify || v.Model != "" || v.Harness != "" || v.Runner != "heavy" {
		t.Errorf("verifier = %+v", v)
	}

	light := f.Runners["light"]
	if light.Queue != "factory-light" || light.Arch != "x86_64" || light.Image == nil ||
		light.Image.Name != "oci.example/light" ||
		light.Image.Installable != "git+https://forge/o/r?rev=abc#packages.x86_64-linux.light-image" ||
		light.Image.Ref != "" {
		t.Errorf("light = %+v %+v", light, light.Image)
	}
	if h := f.Runners["heavy"]; h.Kind != RunnerMicroVM || h.Image != nil || len(h.Hosts) != 1 {
		t.Errorf("heavy = %+v", h)
	}

	a := f.Automations["nightly"]
	if a.Enabled || a.Worker != "foreman" || a.Priority != 3 || len(a.Triggers) != 1 || a.Triggers[0].Cron != "0 3 * * *" || a.Prompt != "Do the nightly thing." {
		t.Errorf("automation = %+v", a)
	}
}

func TestResolveImages(t *testing.T) {
	f, err := resolveFiles(t, base(), Options{
		KnownPackages: []string{"light-image"},
		Images:        StaticImages{"light-image": "oci.example/light@sha256:00"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Runners["light"].Image.Ref; got != "oci.example/light@sha256:00" {
		t.Errorf("image ref = %q", got)
	}

	_, err = resolveFiles(t, base(), Options{Images: StaticImages{}})
	if err == nil || !strings.Contains(err.Error(), "no image for package light-image") {
		t.Errorf("unresolvable image: err = %v", err)
	}
}

func TestHarnessCascade(t *testing.T) {
	files := base()
	files["factory.yaml"] = strings.Replace(files["factory.yaml"], "workerDefaults:\n  runner: light\n",
		"workerDefaults:\n  runner: light\n  harness:\n    type: pi\n    model: factory-default\n    reasoningLevel: high\n", 1)
	files["workers/foreman/worker.md"] = "---\nworkerRole: foreman\n---\n"
	files["workers/implementer/worker.md"] = "---\nworkerRole: implement\nrunner: heavy\nharness:\n  reasoningLevel: null\n---\n"
	f, err := resolveFiles(t, files, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if w := f.Workers["foreman"]; w.Model != "factory-default" || w.ReasoningLevel != "high" {
		t.Errorf("foreman inherits = %+v", w)
	}
	if w := f.Workers["implementer"]; w.Model != "factory-default" || w.ReasoningLevel != "" {
		t.Errorf("implementer clears reasoningLevel = %+v", w)
	}
}

// TestRejects checks that each kind of problem is reported, with a message
// naming it.
func TestRejects(t *testing.T) {
	replace := func(path, old, new string) func(map[string]string) {
		return func(m map[string]string) {
			if !strings.Contains(m[path], old) {
				t.Fatalf("%s does not contain %q", path, old)
			}
			m[path] = strings.Replace(m[path], old, new, 1)
		}
	}
	set := func(path, content string) func(map[string]string) {
		return func(m map[string]string) { m[path] = content }
	}
	appendTo := func(path, s string) func(map[string]string) {
		return func(m map[string]string) { m[path] += s }
	}
	del := func(path string) func(map[string]string) {
		return func(m map[string]string) { delete(m, path) }
	}
	cases := []struct {
		name   string
		change func(map[string]string)
		want   string
	}{
		// Schema and syntax.
		{"unknown key", replace("factory.yaml", "name: test", "name: test\nowner: me"), "does not match the Open Factory Spec 0.2.0 schema factory.schema.json"},
		{"wrong schemaVersion", replace("factory.yaml", `"0.2.0"`, `"0.1"`), "factory.schema.json"},
		{"duplicate key", replace("factory.yaml", "name: test", "name: test\nname: again"), `duplicate key "name"`},
		{"two documents", replace("runners/heavy.yaml", "x-homelab:", "---\nx-homelab:"), "more than one YAML document"},
		{"no frontmatter", set("workers/foreman/worker.md", "You route.\n"), "must begin with a --- frontmatter fence"},
		{"unclosed frontmatter", set("workers/foreman/worker.md", "---\nworkerRole: foreman\n"), "no closing --- frontmatter fence"},
		{"stage without worker", replace("factory.yaml", "      worker: verifier\n", ""), "factory.schema.json"},
		{"missing factory.yaml", del("factory.yaml"), "factory.yaml: missing"},
		{"symlink", nil, "symlinks are not allowed"},

		// Unsupported features.
		{"import file", set("imports/shared.yaml", "source: o/shared\n"), "imports are not supported"},
		{"direct-import override", set("runners/@shared/x.yaml", "platform:\n  linux:\n    dockerImage: x\n"), "no imports"},
		{"extends on factory", replace("factory.yaml", "workerDefaults:", "extends: shared/base\nworkerDefaults:"), "shared settings (extends) are not supported"},
		{"extends on worker", replace("workers/implementer/worker.md", "workerRole: implement", "extends: shared/impl"), "shared workers are not supported"},
		{"extends on blueprint stage", replace("factory.yaml", "    verify:\n      worker: verifier\n      prompt: Build it.\n", "    verify:\n      extends: shared/verify\n"), "imported scopes are not supported"},
		{"hooks", replace("factory.yaml", "workerDefaults:", "hooks:\n  - format: cursor\n    path: /hooks\nworkerDefaults:"), "hooks are not supported"},
		{"worker hooks", replace("workers/foreman/worker.md", "workerRole: foreman", "workerRole: foreman\nhooks: []"), "hooks are not supported"},
		{"benchmark", set("benchmarks/suite/suite.yaml", "name: s\nworker: foreman\ntasks: []\n"), "benchmarks are not supported"},
		{"scorer", set("scorers/q/scorer.md", "---\nname: q\n---\nRubric.\n"), "scorers are not supported yet"},
		{"skills", set("skills/x/SKILL.md", "x"), "skills are not supported yet"},
		{"macos runner", set("runners/mac.yaml", "platform:\n  os: macos\n  mac:\n    version: \"15\"\n"), "only Linux runners are supported"},
		{"windows runner", set("runners/win.yaml", "platform:\n  os: windows\n"), "only Linux runners are supported"},
		{"aarch64 runner", replace("runners/heavy.yaml", "os: linux", "os: linux\n  arch: aarch64"), "only x86_64 runners are supported"},
		{"setupCommands", replace("runners/light.yaml", "platform:", "setupCommands: [true]\nplatform:"), ""},
		{"secrets", replace("workers/foreman/worker.md", "workerRole: foreman", "workerRole: foreman\nsecrets: [X]"), "secrets are not supported"},
		{"harness auth", replace("workers/foreman/worker.md", "model: factory-foreman", "harness:\n  model: factory-foreman\n  auth:\n    source: environment"), "harness.auth is not supported"},
		{"other harness", replace("workers/foreman/worker.md", "model: factory-foreman", "harness:\n  type: claude-code\n  model: factory-foreman"), "only pi is supported"},
		{"model router", replace("workers/foreman/worker.md", "model: factory-foreman", "model: router:shared/fast"), "model routers are not supported"},
		{"model outside factory aliases", replace("workers/foreman/worker.md", "model: factory-foreman", "model: gpt-5"), "must be a factory litellm alias"},
		{"no model", replace("workers/foreman/worker.md", "model: factory-foreman\n", ""), "no model"},
		{"unsupported trigger", replace("automations/nightly/automation.md", "  - provider: schedule", "  - provider: github\n    event: issue_created\n  - provider: schedule"), "trigger github/issue_created is not supported"},
		{"automation override", replace("automations/nightly/automation.md", "enabled: false", "enabled: false\nrunner: heavy"), "runner is not supported on automations"},

		// x-homelab.
		{"x-homelab unknown field", replace("runners/heavy.yaml", "kind: microvm", "kind: microvm\n  queue: q"), "x-homelab at /x-homelab"},
		{"x-homelab wrong place", replace("factory.yaml", "          prompt: Second gate.", "          prompt: Second gate.\n          x-homelab: {}"), "not a place the factory reads x-homelab"},
		{"x-homelab missing on runner", replace("runners/heavy.yaml", "x-homelab:\n  kind: microvm\n  hosts: [wabbajack]\n", ""), "x-homelab: missing"},
		{"openshell without image", replace("runners/light.yaml", "  image:\n    package: light-image\n", ""), "x-homelab at /x-homelab"},
		{"bad time ceiling", replace("factory.yaml", "timeCeiling: 3h", "timeCeiling: soon"), "x-homelab at /blueprint/stages/implement/x-homelab"},

		// Cross-file rules.
		{"no foreman", replace("workers/foreman/worker.md", "workerRole: foreman", "workerRole: triage"), "no worker has workerRole: foreman"},
		{"two foremen", replace("workers/implementer/worker.md", "workerRole: implement", "workerRole: foreman"), "a second foreman"},
		{"root not foreman", replace("factory.yaml", "  worker: foreman\n  start:", "  worker: implementer\n  start:"), "the root scope must be driven by the foreman"},
		{"edge to unknown stage", replace("factory.yaml", "      to: verify", "      to: verfiy"), "verfiy is not a stage of this scope"},
		{"start at end", replace("factory.yaml", "    to: triage", "    to: end"), "a scope cannot start at end"},
		{"end unreachable", func(m map[string]string) {
			replace("factory.yaml", "        - stage: end\n          when: It passed.", "        - stage: triage\n          when: It passed.")(m)
			replace("factory.yaml", "        - stage: end\n          when: It is not.", "        - stage: triage\n          when: It is not.")(m)
		}, "end is not reachable from start"},
		{"unknown worker", replace("factory.yaml", "      worker: verifier", "      worker: checker"), "no workers/checker/worker.md"},
		{"unknown runner", replace("workers/implementer/worker.md", "runner: heavy", "runner: huge"), "no runners/huge.yaml"},
		{"missing prompt file", replace("factory.yaml", "file: stages/triage.md", "file: stages/missing.md"), "no such file"},
		{"escaping prompt file", replace("factory.yaml", "file: stages/triage.md", "file: ../etc/passwd"), "must be a clean path inside the factory tree"},
		{"unused prompt file", set("stages/old.md", "Old.\n"), "no stage uses this prompt file"},
		{"unknown file", set("worker/foreman.md", "x"), "not part of an Open Factory Spec tree"},
		{"bad name", set("workers/Fore Man/worker.md", "---\nmodel: factory-x\n---\n"), "must match"},
		{"machinery with model", replace("workers/verifier/worker.md", "runner: heavy", "runner: heavy\nmodel: factory-x"), "takes no model or harness"},
		{"machinery with body", set("workers/verifier/worker.md", "---\nrunner: heavy\nx-homelab:\n  machinery: verify\n---\nDo it.\n"), "its body must be empty"},
		{"verify on openshell", replace("workers/verifier/worker.md", "runner: heavy", "runner: light"), "needs a microvm runner"},
		{"fresh sandbox on microvm", replace("workers/implementer/worker.md", "runner: heavy", "runner: heavy\nx-homelab:\n  freshSandbox: true"), "applies to openshell runners only"},
		{"spawnableBy", replace("workers/implementer/worker.md", "runner: heavy", "runner: heavy\nspawnableBy: [foreman]"), "spawnableBy must not be declared"},
		{"two repositories", replace("factory.yaml", "    name: r\n", "    name: r\n  - owner: o\n    name: s\n"), "exactly one repository"},
		{"other forge", replace("factory.yaml", "[forgejo]", "[github]"), "must be forgejo"},
		{"automation stage missing", replace("automations/nightly/automation.md", "enabled: false", "enabled: false\nstage: deploy"), "no such blueprint stage"},
		{"two unnamed schedules", replace("automations/nightly/automation.md", "---\nDo", "  - provider: schedule\n    event: cron_fired\n    schedule:\n      cron: \"@hourly\"\n---\nDo"), "at most one schedule may omit its name"},
		{"stage name reused in nested scope", appendTo("factory.yaml", "    review:\n      worker: implementer\n      start:\n        to: triage\n      stages:\n        triage:\n          worker: implementer\n          prompt: x\n          to: end\n      to: end\n"), "stage name triage is already used"},
		{"foreman drives nested scope", appendTo("factory.yaml", "    review:\n      worker: foreman\n      start:\n        to: inner\n      stages:\n        inner:\n          worker: implementer\n          prompt: x\n          to: end\n      to: end\n"), "the foreman cannot drive a nested scope"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := base()
			var fsys fstest.MapFS
			if c.change != nil {
				c.change(files)
				fsys = mapFS(files)
			} else {
				fsys = mapFS(files)
				fsys["workers/linked/worker.md"] = &fstest.MapFile{Data: []byte("../foreman/worker.md"), Mode: 0o777 | os.ModeSymlink}
			}
			_, err := Resolve(context.Background(), fsys, Options{})
			if err == nil {
				t.Fatal("resolved without error")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error does not mention %q:\n%v", c.want, err)
			}
		})
	}
}

func TestKnownPackages(t *testing.T) {
	_, err := resolveFiles(t, base(), Options{KnownPackages: []string{"other-image"}})
	if err == nil || !strings.Contains(err.Error(), "the flake has no packages.x86_64-linux.light-image") {
		t.Errorf("err = %v", err)
	}
}

func TestSplitFrontmatter(t *testing.T) {
	for _, c := range []struct{ in, front, body string }{
		{"---\na: 1\n---\nbody\n", "a: 1", "body\n"},
		{"---\r\na: 1\r\n---\r\nbody\r\n", "a: 1", "body\n"},
		{"---\n---\nbody", "", "body"},
		{"---\na: 1\n---", "a: 1", ""},
		{"---\na: 1\n---\n", "a: 1", ""},
	} {
		front, body, err := splitFrontmatter([]byte(c.in))
		if err != nil || string(front) != c.front || string(body) != c.body {
			t.Errorf("splitFrontmatter(%q) = %q, %q, %v", c.in, front, body, err)
		}
	}
}

func TestResolveCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_GLOBAL=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(files map[string]string) {
		for p, c := range files {
			full := filepath.Join(repo, "factory", p)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	run("init", "-q", "-b", "main")
	write(base())
	run("add", "-A")
	run("commit", "-q", "-m", "one")

	// A later commit breaks the definition; the pinned commit still resolves.
	write(map[string]string{"factory.yaml": "name: broken\n"})
	if err := os.Symlink("../foreman/worker.md", filepath.Join(repo, "factory/workers/linked.md")); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-q", "-m", "two")

	f, err := ResolveCommit(context.Background(), repo, "HEAD~1", "factory", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Commit) != 40 || !strings.Contains(f.Runners["light"].Image.Installable, "?rev="+f.Commit+"#packages.") {
		t.Errorf("commit %q, installable %q", f.Commit, f.Runners["light"].Image.Installable)
	}

	_, err = ResolveCommit(context.Background(), repo, "HEAD", "factory", Options{})
	if err == nil || !strings.Contains(err.Error(), "symlinks are not allowed") || !strings.Contains(err.Error(), "factory.schema.json") {
		t.Errorf("broken commit: err = %v", err)
	}
}

func TestNestedScope(t *testing.T) {
	files := base()
	files["factory.yaml"] = strings.Replace(files["factory.yaml"], "      to: verify\n", "      to: review\n", 1)
	files["factory.yaml"] += `    review:
      worker: judge
      start:
        to: read
      stages:
        read:
          worker: judge
          prompt: Read it.
          to: grade
        grade:
          worker: implementer
          prompt: Grade it.
          to: end
      to: verify
`
	files["workers/judge/worker.md"] = "---\nmodel: factory-judge\n---\n"
	f, err := resolveFiles(t, files, Options{})
	if err != nil {
		t.Fatal(err)
	}
	review := f.StageByName("review")
	if review.Scope == nil || review.Scope.Worker != "judge" || review.TimeCeiling != 0 || review.Prompt != "" {
		t.Fatalf("review = %+v", review)
	}
	if read, grade := f.StageByName("read"), f.StageByName("grade"); !read.Inline || grade.Inline || grade.TimeCeiling != Duration(2*time.Hour) {
		t.Errorf("read = %+v, grade = %+v", read, grade)
	}
}
