package session

import (
	"archive/tar"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/browser-sessions/internal/incusvm"
	"homelab/browser-sessions/internal/linode"
)

type fakeLinode struct {
	mu        sync.Mutex
	next      int
	instances map[int]linode.Instance
	userData  map[int]string
	booted    map[int]string
	deleted   []int
}

func newFakeLinode() *fakeLinode {
	return &fakeLinode{next: 100, instances: map[int]linode.Instance{}, userData: map[int]string{}, booted: map[int]string{}}
}

func (f *fakeLinode) Regions(context.Context) ([]linode.Region, error) {
	return []linode.Region{
		{ID: "de-fra-2", Label: "Frankfurt 2", Country: "de", Status: "ok", Capabilities: []string{"Linodes", "Metadata"}},
		{ID: "us-old", Label: "Old", Country: "us", Status: "ok", Capabilities: []string{"Linodes"}},
	}, nil
}

func (f *fakeLinode) PrivateImages(context.Context) ([]linode.Image, error) {
	t := func(s string) linode.Time { v, _ := time.Parse(time.RFC3339, s); return linode.Time{Time: v} }
	return []linode.Image{
		{ID: "private/1", Label: "linode-exit-old", Status: "available", Created: t("2026-01-01T00:00:00Z")},
		{ID: "private/2", Label: "linode-exit-new", Status: "available", Created: t("2026-12-01T00:00:00Z")},
		{ID: "private/3", Label: "linode-exit-pending", Status: "pending_upload", Created: t("2026-12-05T00:00:00Z")},
		{ID: "private/4", Label: "other", Status: "available", Created: t("2026-12-06T00:00:00Z")},
	}, nil
}

func (f *fakeLinode) Instances(_ context.Context, tag string) ([]linode.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []linode.Instance
	for _, in := range f.instances {
		for _, t := range in.Tags {
			if t == tag {
				out = append(out, in)
			}
		}
	}
	return out, nil
}

func (f *fakeLinode) Create(_ context.Context, o linode.CreateOpts) (linode.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if o.Image != "private/2" {
		return linode.Instance{}, fmt.Errorf("image %s, want the newest available", o.Image)
	}
	f.next++
	in := linode.Instance{ID: f.next, Label: o.Label, Region: o.Region, Status: "offline", Tags: o.Tags,
		IPv4: []string{"192.168.1.5", fmt.Sprintf("203.0.113.%d", f.next%250)}, Created: linode.Time{Time: time.Now()}}
	f.instances[in.ID] = in
	f.userData[in.ID] = o.UserData
	return in, nil
}

func (f *fakeLinode) Boot(_ context.Context, id int, kernel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.booted[id] = kernel
	return nil
}

func (f *fakeLinode) Delete(_ context.Context, id int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.instances, id)
	f.deleted = append(f.deleted, id)
	return nil
}

func (f *fakeLinode) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.instances)
}

type fakeVMs struct {
	mu sync.Mutex
	// files is the download folder tar sends; tarErr breaks the stream.
	files   map[string]string
	tarErr  bool
	vms     map[string]incusvm.VM
	exitIP  func(config map[string]string) string
	started map[string]int
}

func newFakeVMs() *fakeVMs {
	return &fakeVMs{vms: map[string]incusvm.VM{}, started: map[string]int{},
		exitIP: func(c map[string]string) string {
			// The tunnel works: the VM is seen as the endpoint in its config.
			for _, l := range strings.Split(c["user.wireguard"], "\n") {
				if v, ok := strings.CutPrefix(l, "Endpoint = "); ok {
					return strings.TrimSuffix(v, ":51820")
				}
			}
			return ""
		}}
}

func (f *fakeVMs) List(context.Context) ([]incusvm.VM, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []incusvm.VM
	for _, v := range f.vms {
		out = append(out, v)
	}
	return out, nil
}

func (f *fakeVMs) Launch(_ context.Context, name string, config map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vms[name] = incusvm.VM{Name: name, Status: "Running", Config: config, Created: time.Now()}
	return nil
}

func (f *fakeVMs) Delete(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.vms, name)
	return nil
}

func (f *fakeVMs) Run(_ context.Context, name string, command []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.vms[name]
	if !ok {
		return "", fmt.Errorf("no VM %s", name)
	}
	return f.exitIP(v.Config) + "\n", nil
}

// Start serves an in-memory MCP server with one tool, echo, in place of the
// VM's stdio server.
func (f *fakeVMs) Start(name string, command []string, _ io.Writer) (*incusvm.Process, error) {
	if command[0] == "/bin/sh" {
		return f.tar()
	}
	f.mu.Lock()
	f.started[command[0]]++
	f.mu.Unlock()
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	type echoIn struct {
		Text string `json:"text"`
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "echo"}, func(_ context.Context, _ *mcp.CallToolRequest, in echoIn) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: name + ":" + in.Text}}}, nil, nil
	})
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	go func() {
		_ = srv.Run(context.Background(), &mcp.IOTransport{Reader: inR, Writer: outW})
		outW.Close()
		close(done)
	}()
	return &incusvm.Process{Stdout: outR, Stdin: inW, Done: done}, nil
}

func testManager(ln *fakeLinode, vms *fakeVMs) *Manager {
	return NewManager(ln, vms, Config{
		Tag: "browser-sessions", ImagePrefix: "linode-exit", Type: "g6-nanode-1", MaxSessions: 2,
		IdleTimeout: 30 * time.Minute, ReadyTimeout: 2 * time.Second, OrphanGrace: 10 * time.Minute,
		IPCheckURL: "https://ip.example",
		Servers:    map[string][]string{"playwright": {"/bin/pw"}, "computer": {"/bin/cu"}},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestStartReady(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	m := testManager(ln, vms)
	info, err := m.Start(context.Background(), "de-fra-2", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if info.State != Ready || info.Region != "de-fra-2" || !strings.HasPrefix(info.ExitIP, "203.0.113.") {
		t.Fatalf("info = %+v", info)
	}
	if ln.booted[101] != "linode/grub2" {
		t.Errorf("boot kernel = %q", ln.booted[101])
	}
	inst := ln.instances[101]
	if inst.Label != "bs-"+info.ID || len(inst.Tags) != 1 || inst.Tags[0] != "browser-sessions" {
		t.Errorf("linode = %+v", inst)
	}
	ud := ln.userData[101]
	vm := vms.vms["bs-"+info.ID]
	if !strings.Contains(ud, "PRIVATE_KEY=") || !strings.Contains(ud, "PEER_PUBLIC_KEY=") {
		t.Errorf("user data = %q", ud)
	}
	// The exit's peer is the VM's key and the VM's peer is the exit's key.
	peer := strings.TrimSpace(strings.SplitN(strings.Split(ud, "PEER_PUBLIC_KEY=")[1], "\n", 2)[0])
	if b, err := base64.StdEncoding.DecodeString(peer); err != nil || len(b) != 32 {
		t.Errorf("peer key %q", peer)
	}
	if !strings.Contains(vm.Config["user.wireguard"], "Endpoint = "+info.ExitIP+":51820") {
		t.Errorf("wg config = %q", vm.Config["user.wireguard"])
	}
	if vm.Config["user.session-region"] != "de-fra-2" {
		t.Errorf("vm config = %v", vm.Config)
	}
}

func TestStartRefusals(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	m := testManager(ln, vms)
	if _, err := m.Start(context.Background(), "us-old", time.Second); err == nil {
		t.Error("started in a region without Metadata")
	}
	for i := 0; i < 2; i++ {
		if _, err := m.Start(context.Background(), "de-fra-2", 5*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Start(context.Background(), "de-fra-2", time.Second); err == nil {
		t.Error("started more than MaxSessions")
	}
	addrs := map[string]bool{}
	for _, v := range vms.vms {
		addrs[v.Config["user.ipv4"]] = true
	}
	if len(addrs) != 2 || !addrs["10.231.0.10"] || !addrs["10.231.0.11"] {
		t.Errorf("VM addresses %v, want 10.231.0.10 and .11", addrs)
	}
}

func TestStartFailsAndCleansUp(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	vms.exitIP = func(map[string]string) string { return "198.51.100.1" } // home, not the exit
	m := testManager(ln, vms)
	_, err := m.Start(context.Background(), "de-fra-2", 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "not through the exit") {
		t.Fatalf("err = %v", err)
	}
	if ln.count() != 0 || len(vms.vms) != 0 || len(m.List()) != 0 {
		t.Errorf("left behind: %d linodes, %d vms, %d sessions", ln.count(), len(vms.vms), len(m.List()))
	}
}

func TestEnd(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	m := testManager(ln, vms)
	info, _ := m.Start(context.Background(), "de-fra-2", 5*time.Second)
	if err := m.End(info.ID); err != nil {
		t.Fatal(err)
	}
	if ln.count() != 0 || len(vms.vms) != 0 || len(m.List()) != 0 {
		t.Error("session not torn down")
	}
	if err := m.End(info.ID); err == nil {
		t.Error("ended a session twice")
	}
}

func TestCallForwardsAndReconnects(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	m := testManager(ln, vms)
	info, _ := m.Start(context.Background(), "de-fra-2", 5*time.Second)
	ctx := context.Background()
	res, err := m.Call(ctx, info.ID, "playwright", "echo", map[string]any{"text": "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Content[0].(*mcp.TextContent).Text; got != "bs-"+info.ID+":hi" {
		t.Errorf("result %q", got)
	}
	if _, err := m.Call(ctx, info.ID, "playwright", "echo", map[string]any{"text": "again"}); err != nil {
		t.Fatal(err)
	}
	if vms.started["/bin/pw"] != 1 {
		t.Errorf("playwright started %d times, want 1 (connection reused)", vms.started["/bin/pw"])
	}
	// The server exits: the next call starts it again.
	m.sessions[info.ID].mu.Lock()
	m.sessions[info.ID].clients["playwright"].proc.Stdin.Close()
	done := m.sessions[info.ID].clients["playwright"].proc.Done
	m.sessions[info.ID].mu.Unlock()
	<-done
	if _, err := m.Call(ctx, info.ID, "playwright", "echo", map[string]any{"text": "back"}); err != nil {
		t.Fatal(err)
	}
	if vms.started["/bin/pw"] != 2 {
		t.Errorf("playwright started %d times, want 2", vms.started["/bin/pw"])
	}
	if _, err := m.Call(ctx, "nope", "playwright", "echo", nil); err == nil {
		t.Error("called an unknown session")
	}
}

func TestReconcile(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	m := testManager(ln, vms)
	ctx := context.Background()
	a, _ := m.Start(ctx, "de-fra-2", 5*time.Second)
	b, _ := m.Start(ctx, "de-fra-2", 5*time.Second)

	// A restarted service adopts both sessions.
	m2 := testManager(ln, vms)
	if err := m2.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if len(m2.List()) != 2 {
		t.Fatalf("adopted %d sessions", len(m2.List()))
	}
	waitFor(t, "adopted sessions ready", func() bool { return countState(m2, Ready) == 2 })

	// Session a goes idle; b loses its VM; an old Linode and VM are orphans.
	now := time.Now()
	m2.now = func() time.Time { return now.Add(time.Hour) }
	m2.sessions[b.ID].lastUsed = now.Add(time.Hour)
	vms.Delete(ctx, "bs-"+b.ID)
	ln.mu.Lock()
	ln.instances[999] = linode.Instance{ID: 999, Label: "bs-orphan", Tags: []string{"browser-sessions"},
		Created: linode.Time{Time: now.Add(-20 * time.Minute)}}
	ln.instances[998] = linode.Instance{ID: 998, Label: "bs-young", Tags: []string{"browser-sessions"},
		Created: linode.Time{Time: now.Add(55 * time.Minute)}}
	ln.mu.Unlock()
	vms.vms["bs-lonely"] = incusvm.VM{Name: "bs-lonely", Created: now.Add(-20 * time.Minute)}

	if err := m2.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(m2.List()); n != 0 {
		t.Errorf("%d sessions left, want 0 (a idle, b half gone)", n)
	}
	if _, ok := ln.instances[999]; ok {
		t.Error("orphan Linode kept")
	}
	if _, ok := ln.instances[998]; !ok {
		t.Error("Linode younger than the grace period deleted")
	}
	if _, ok := vms.vms["bs-lonely"]; ok {
		t.Error("orphan VM kept")
	}
	if _, ok := vms.vms["bs-"+a.ID]; ok {
		t.Error("idle session's VM kept")
	}
}

func (f *fakeVMs) SetConfig(_ context.Context, name, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.vms[name]
	if !ok {
		return fmt.Errorf("no VM %s", name)
	}
	v.Config[key] = value
	return nil
}

func (f *fakeVMs) config(name, key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.vms[name].Config[key]
}

func (f *fakeVMs) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.vms)
}

func (f *fakeVMs) breakTunnel() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exitIP = func(map[string]string) string { return "198.51.100.1" }
}

func countState(m *Manager, st State) int {
	n := 0
	for _, in := range m.List() {
		if in.State == st {
			n++
		}
	}
	return n
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEndWhileStarting(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	vms.breakTunnel() // never ready: the start would wait out ReadyTimeout
	m := testManager(ln, vms)
	info, err := m.Start(context.Background(), "de-fra-2", 50*time.Millisecond)
	if err != nil || info.State != Starting {
		t.Fatalf("start: %v %+v", err, info)
	}
	began := time.Now()
	if err := m.End(info.ID); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(began); d > time.Second {
		t.Errorf("End took %s: it should cancel the start, not wait it out", d)
	}
	if ln.count() != 0 || vms.count() != 0 || len(m.List()) != 0 {
		t.Errorf("left behind: %d linodes, %d vms, %d sessions", ln.count(), vms.count(), len(m.List()))
	}
}

func TestAdoptedSessionIsCheckedBeforeReady(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	m := testManager(ln, vms)
	if _, err := m.Start(context.Background(), "de-fra-2", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	// The service restarts and the tunnel no longer works.
	vms.breakTunnel()
	m2 := testManager(ln, vms)
	if err := m2.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if countState(m2, Starting) != 1 {
		t.Fatalf("adopted session state: %+v, want starting", m2.List())
	}
	// ReadyTimeout (2 s) passes without the tunnel: both halves go.
	waitFor(t, "teardown", func() bool { return ln.count() == 0 && vms.count() == 0 && len(m2.List()) == 0 })
}

func TestFirstReconcileDeletesHalvesAtOnce(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	now := time.Now()
	ln.instances[500] = linode.Instance{ID: 500, Label: "bs-half", Tags: []string{"browser-sessions"},
		Created: linode.Time{Time: now}}
	vms.vms["bs-other"] = incusvm.VM{Name: "bs-other", Created: now, Config: map[string]string{}}
	m := testManager(ln, vms)
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ln.count() != 0 || vms.count() != 0 {
		t.Errorf("a new pod kept halves: %d linodes, %d vms", ln.count(), vms.count())
	}
	// Later reconciles wait out the grace period.
	ln.instances[501] = linode.Instance{ID: 501, Label: "bs-half2", Tags: []string{"browser-sessions"},
		Created: linode.Time{Time: now}}
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ln.count() != 1 {
		t.Error("a young half was deleted after the first reconcile")
	}
}

func TestLastUsedSurvivesRestart(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	m := testManager(ln, vms)
	info, _ := m.Start(context.Background(), "de-fra-2", 5*time.Second)
	used := time.Now().Add(-20 * time.Minute).Truncate(time.Second)
	m.now = func() time.Time { return used }
	m.sessions[info.ID].persisted = time.Time{}
	if _, err := m.Call(context.Background(), info.ID, "playwright", "echo", map[string]any{"text": "x"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "last use recorded", func() bool { return vms.config("bs-"+info.ID, lastUsedKey) != "" })

	m2 := testManager(ln, vms)
	if err := m2.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "adopted ready", func() bool { return countState(m2, Ready) == 1 })
	if got := m2.List()[0].LastUsed; !got.Equal(used) {
		t.Errorf("adopted last_used %s, want %s", got, used)
	}
	// Idle for 20 minutes already: 11 more ends it, not 31.
	m2.now = func() time.Time { return used.Add(31 * time.Minute) }
	if err := m2.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(m2.List()) != 0 {
		t.Error("idle clock restarted on adoption")
	}
}

func TestWait(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	vms.breakTunnel()
	m := testManager(ln, vms)
	info, err := m.Start(context.Background(), "de-fra-2", 10*time.Millisecond)
	if err != nil || info.State != Starting {
		t.Fatalf("start: %v %+v", err, info)
	}
	if in, err := m.Wait(context.Background(), info.ID, 10*time.Millisecond); err != nil || in.State != Starting {
		t.Fatalf("wait while starting: %v %+v", err, in)
	}
	// ReadyTimeout (2 s) passes without the tunnel.
	if in, err := m.Wait(context.Background(), info.ID, 5*time.Second); err == nil || in.State != Failed {
		t.Fatalf("wait on a failing start: %v %+v", err, in)
	}

	m2 := testManager(newFakeLinode(), newFakeVMs())
	info, err = m2.Start(context.Background(), "de-fra-2", 0)
	if err != nil {
		t.Fatal(err)
	}
	if in, err := m2.Wait(context.Background(), info.ID, 5*time.Second); err != nil || in.State != Ready {
		t.Fatalf("wait until ready: %v %+v", err, in)
	}
	if _, err := m.Wait(context.Background(), "nope", time.Millisecond); err == nil {
		t.Error("waited on a session that does not exist")
	}
}

// tar plays the export's tar of the download folder.
func (f *fakeVMs) tar() (*incusvm.Process, error) {
	f.mu.Lock()
	files, broken := f.files, f.tarErr
	f.mu.Unlock()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer inR.Close()
		tw := tar.NewWriter(outW)
		names := make([]string, 0, len(files))
		for n := range files {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			_ = tw.WriteHeader(&tar.Header{Name: "./" + n, Mode: 0o644, Size: int64(len(files[n])), Typeflag: tar.TypeReg})
			_, _ = tw.Write([]byte(files[n]))
		}
		if broken {
			outW.CloseWithError(errors.New("exec failed"))
			return
		}
		_ = tw.Close()
		outW.Close()
	}()
	return &incusvm.Process{Stdout: outR, Stdin: inW, Done: done}, nil
}

type fakeStore struct {
	mu   sync.Mutex
	objs map[string]string
}

func (s *fakeStore) Put(_ context.Context, key string, body io.Reader) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objs[key] = string(b)
	return nil
}

func (s *fakeStore) keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k := range s.objs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestEndKeepsDownloads(t *testing.T) {
	for _, broken := range []bool{false, true} {
		ln, vms := newFakeLinode(), newFakeVMs()
		vms.files = map[string]string{"report.csv": "a,b\n", "sub/data.bin": "xyz", "big.zip.crdownload": "partial"}
		vms.tarErr = broken
		st := &fakeStore{objs: map[string]string{}}
		m := testManager(ln, vms)
		m.cfg.Downloads, m.cfg.DownloadsDir = st, "/home/claude/Downloads"
		info, err := m.Start(context.Background(), "de-fra-2", 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.End(info.ID); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "Linode and VM deleted", func() bool { return ln.count() == 0 && vms.count() == 0 })
		want := []string{info.ID + "/report.csv", info.ID + "/sub/data.bin"}
		got := st.keys()
		if !broken && fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("stored %v, want %v", got, want)
		}
		if !broken && st.objs[info.ID+"/report.csv"] != "a,b\n" {
			t.Errorf("report.csv = %q", st.objs[info.ID+"/report.csv"])
		}
	}
}

func TestOrphanVMKeepsDownloads(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	vms.files = map[string]string{"x.txt": "x"}
	st := &fakeStore{objs: map[string]string{}}
	_ = vms.Launch(context.Background(), "bs-orphan1", map[string]string{})
	m := testManager(ln, vms)
	m.cfg.Downloads, m.cfg.DownloadsDir = st, "/d"
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "orphan VM deleted", func() bool { return vms.count() == 0 })
	if got := st.keys(); fmt.Sprint(got) != "[orphan1/x.txt]" {
		t.Errorf("stored %v", got)
	}
}

func TestRetiringPairNotAdopted(t *testing.T) {
	ln, vms := newFakeLinode(), newFakeVMs()
	m := testManager(ln, vms)
	info, err := m.Start(context.Background(), "de-fra-2", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// As while retire waits for downloads: out of the list, both halves left.
	m.mu.Lock()
	delete(m.sessions, info.ID)
	m.retiring["bs-"+info.ID] = true
	m.mu.Unlock()
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(m.List()) != 0 || ln.count() != 1 || vms.count() != 1 {
		t.Errorf("reconcile touched a retiring pair: %d sessions, %d linodes, %d vms", len(m.List()), ln.count(), vms.count())
	}
}
