// Package session runs browser sessions. Each is two disposable machines
// that live and die together: a Linode exit, created from the linode-exit
// image in the region asked for, and an ephemeral Incus VM on lydia whose
// only way out is a WireGuard tunnel to that exit. Both are named bs-<id>.
//
// When a session ends its Linode goes at once; its VM goes once the files in
// its download folder have been stored (Config.Downloads), in the background.
// Nothing else is kept outside the two machines. On start and every minute,
// Reconcile rebuilds the session list from the Linodes and the VMs:
//   - A pair it does not know (the service restarted) is adopted as starting
//     and checked like a new session before it counts as ready. Its idle clock
//     carries on from the time recorded on the VM.
//   - Either half without the other is deleted, at once on the first
//     Reconcile (a new pod has no start in flight), otherwise after
//     OrphanGrace.
//   - Sessions idle for longer than the idle timeout are ended.
//
// A session can be ended while it starts: the start is cancelled where it is
// and whatever exists of it is deleted.
package session

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/browser-sessions/internal/downloads"
	"homelab/browser-sessions/internal/incusvm"
	"homelab/browser-sessions/internal/linode"
	"homelab/browser-sessions/internal/wg"
)

// Linode is the part of the Linode API sessions use (linode.Client).
type Linode interface {
	Regions(ctx context.Context) ([]linode.Region, error)
	PrivateImages(ctx context.Context) ([]linode.Image, error)
	Instances(ctx context.Context, tag string) ([]linode.Instance, error)
	Create(ctx context.Context, o linode.CreateOpts) (linode.Instance, error)
	Boot(ctx context.Context, id int, kernel string) error
	Delete(ctx context.Context, id int) error
}

// VMs is the part of Incus sessions use (incusvm.Client).
type VMs interface {
	List(ctx context.Context) ([]incusvm.VM, error)
	Launch(ctx context.Context, name string, config map[string]string) error
	Delete(ctx context.Context, name string) error
	Run(ctx context.Context, name string, command []string) (string, error)
	Start(name string, command []string, stderr io.Writer) (*incusvm.Process, error)
	SetConfig(ctx context.Context, name, key, value string) error
	Resources(ctx context.Context, pool string) (incusvm.Host, error)
	MemoryUsage(ctx context.Context, name string) (usage uint64, found bool, err error)
}

type Config struct {
	// Tag marks the Linodes this service owns.
	Tag string
	// ImagePrefix is the label prefix of the uploaded linode-exit images;
	// the newest available one is used.
	ImagePrefix string
	// Type is the Linode plan, such as g6-nanode-1.
	Type        string
	MaxSessions int
	// Capacity is checked before a session starts, so that lydia never gets
	// a VM it cannot hold.
	Capacity Capacity
	// IdleTimeout ends a session this long after its last tool call.
	IdleTimeout time.Duration
	// ReadyTimeout bounds bringing a session up.
	ReadyTimeout time.Duration
	// OrphanGrace is how old a Linode or VM without its other half must be
	// before Reconcile deletes it.
	OrphanGrace time.Duration
	// IPCheckURL answers with the caller's IP address in plain text. A
	// session is ready when, fetched from inside the VM, it shows the exit.
	IPCheckURL string
	// Servers maps an MCP server name to its command in the VM.
	Servers map[string][]string
	// Downloads, if set, keeps each session's downloads (DownloadsDir in
	// the VM) as <session>/... before its VM is deleted.
	Downloads    downloads.Store
	DownloadsDir string
}

type State string

const (
	Starting State = "starting"
	Ready    State = "ready"
	Failed   State = "failed"
)

const namePrefix = "bs-"

// The VM records when its session was last used, so that the idle clock
// survives a restart of this service. Written at most every persistEvery.
const (
	lastUsedKey  = "user.session-last-used"
	persistEvery = time.Minute
)

// Session is one browser session.
type Session struct {
	ID       string
	Region   string
	LinodeID int
	ExitIP   string
	Created  time.Time

	state    State
	err      string
	lastUsed time.Time
	ready    chan struct{} // closed when state leaves Starting
	// cancel stops bringing the session up (End while starting).
	cancel context.CancelFunc
	// persisted is when lastUsed was last written to the VM.
	persisted time.Time
	// bringUpCtx is the context bringUp runs under; s.cancel cancels it.
	bringUpCtx context.Context

	mu      sync.Mutex
	clients map[string]*client
}

type client struct {
	cs   *mcp.ClientSession
	proc *incusvm.Process
}

func (s *Session) name() string { return namePrefix + s.ID }

// Info is what the tools report about a session.
type Info struct {
	ID        string    `json:"id"`
	State     State     `json:"state"`
	Region    string    `json:"region"`
	ExitIP    string    `json:"exit_ip,omitempty"`
	Created   time.Time `json:"created"`
	LastUsed  time.Time `json:"last_used"`
	EndsAfter string    `json:"ends_if_idle_until,omitempty"`
	Error     string    `json:"error,omitempty"`
}

// Manager owns the sessions.
type Manager struct {
	ln  Linode
	vms VMs
	cfg Config
	log *slog.Logger
	now func() time.Time

	mu       sync.Mutex
	launchMu sync.Mutex // one launch at a time, so two VMs never pick the same address
	// startMu makes Start's capacity check and its insert into sessions one
	// step, so two starts cannot both take the last room on lydia.
	startMu sync.Mutex
	// reconciled is set after the first Reconcile, which deletes halves
	// without waiting out OrphanGrace: a new pod has nothing in flight.
	reconciled bool
	sessions   map[string]*Session
	// retiring holds the VMs being exported and deleted, so Reconcile does
	// not start on them again.
	retiring map[string]bool
}

func NewManager(ln Linode, vms VMs, cfg Config, log *slog.Logger) *Manager {
	return &Manager{ln: ln, vms: vms, cfg: cfg, log: log, now: time.Now, sessions: map[string]*Session{},
		retiring: map[string]bool{}}
}

func (m *Manager) info(s *Session) Info {
	in := Info{ID: s.ID, State: s.state, Region: s.Region, ExitIP: s.ExitIP, Created: s.Created,
		LastUsed: s.lastUsed, Error: s.err}
	if s.state == Ready {
		in.EndsAfter = s.lastUsed.Add(m.cfg.IdleTimeout).UTC().Format(time.RFC3339)
	}
	return in
}

// Region is a Linode region a session can exit in.
type Region struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Country string `json:"country"`
}

// newestImage is the newest available linode-exit image.
func (m *Manager) newestImage(ctx context.Context) (linode.Image, error) {
	imgs, err := m.ln.PrivateImages(ctx)
	if err != nil {
		return linode.Image{}, err
	}
	var best linode.Image
	for _, img := range imgs {
		if strings.HasPrefix(img.Label, m.cfg.ImagePrefix) && img.Status == "available" &&
			img.Created.After(best.Created.Time) {
			best = img
		}
	}
	if best.ID == "" {
		return best, fmt.Errorf("no available Linode image labelled %s*", m.cfg.ImagePrefix)
	}
	return best, nil
}

// regions lists the regions a session can start in: those with the
// Metadata service, which the exit reads its keys from. An uploaded image
// deploys in every region (more slowly outside the one it was uploaded to).
func (m *Manager) regions(ctx context.Context) ([]Region, linode.Image, error) {
	img, err := m.newestImage(ctx)
	if err != nil {
		return nil, img, err
	}
	all, err := m.ln.Regions(ctx)
	if err != nil {
		return nil, img, err
	}
	var out []Region
	for _, r := range all {
		if r.Status != "ok" || !r.Has("Metadata") || !r.Has("Linodes") {
			continue
		}
		out = append(out, Region{ID: r.ID, Label: r.Label, Country: r.Country})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, img, nil
}

func newID() (string, error) {
	const alphabet = "abcdefghijkmnpqrstuvwxyz23456789"
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b), nil
}

// Start begins a session in region and waits up to wait for it to be ready.
// A session still starting when wait runs out keeps starting; its state
// shows in List.
func (m *Manager) Start(ctx context.Context, region string, wait time.Duration) (Info, error) {
	regions, img, err := m.regions(ctx)
	if err != nil {
		return Info{}, err
	}
	ok := false
	for _, r := range regions {
		ok = ok || r.ID == region
	}
	if !ok {
		return Info{}, fmt.Errorf("region %q is not available; list_regions has the ones that are", region)
	}
	id, err := newID()
	if err != nil {
		return Info{}, err
	}
	now := m.now()
	s := &Session{ID: id, Region: region, Created: now, lastUsed: now, state: Starting,
		ready: make(chan struct{}), clients: map[string]*client{}}

	ctx2, cancel := context.WithTimeout(context.Background(), m.cfg.ReadyTimeout)
	s.cancel = cancel

	if err := m.admit(ctx, s); err != nil {
		cancel()
		m.log.Warn("start refused", "err", err)
		return Info{}, err
	}

	log := m.log.With("session", s.ID, "region", s.Region)
	go m.bringUp(ctx2, s, true, func(ctx context.Context) error { return m.provision(ctx, s, img.ID, log) })
	return m.wait(ctx, s, wait)
}

// admit adds s to the sessions if the session limit and lydia's capacity
// allow it. Nothing is created yet.
func (m *Manager) admit(ctx context.Context, s *Session) error {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	m.mu.Lock()
	if len(m.sessions) >= m.cfg.MaxSessions {
		n := len(m.sessions)
		m.mu.Unlock()
		return fmt.Errorf("already %d sessions, the most allowed: end one first", n)
	}
	// An ended session's VM counts against lydia's project limit until its
	// downloads are stored.
	if len(m.sessions)+len(m.retiring) >= m.cfg.MaxSessions {
		m.mu.Unlock()
		return fmt.Errorf("an ended session is still saving its downloads; try again in a minute")
	}
	names := make([]string, 0, len(m.sessions)+len(m.retiring))
	for _, other := range m.sessions {
		names = append(names, other.name())
	}
	for name := range m.retiring {
		names = append(names, name)
	}
	m.mu.Unlock()

	if err := m.checkCapacity(ctx, names); err != nil {
		return err
	}
	m.mu.Lock()
	m.sessions[s.ID] = s
	m.mu.Unlock()
	return nil
}

// Wait waits up to wait for session id to leave starting and returns it as
// it is then. A session that failed to start is an error.
func (m *Manager) Wait(ctx context.Context, id string, wait time.Duration) (Info, error) {
	m.mu.Lock()
	s, ok := m.sessions[id]
	m.mu.Unlock()
	if !ok {
		return Info{}, fmt.Errorf("no session %s; start_session makes one", id)
	}
	return m.wait(ctx, s, wait)
}

func (m *Manager) wait(ctx context.Context, s *Session, wait time.Duration) (Info, error) {
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-s.ready:
	case <-t.C:
	case <-ctx.Done():
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	in := m.info(s)
	if s.state == Failed {
		return in, fmt.Errorf("session %s failed to start: %s", s.ID, s.err)
	}
	return in, nil
}

// bringUp runs work (provisioning a new session, or waiting for an adopted
// one's tunnel) under ctx, whose cancel is s.cancel. On success the session
// is ready, its idle clock restarted if touch is set. On failure, timeout or
// cancellation (End while starting) it is removed and both halves deleted,
// before s.ready closes, so whoever waits on it finds nothing left.
func (m *Manager) bringUp(ctx context.Context, s *Session, touch bool, work func(context.Context) error) {
	defer s.cancel()
	log := m.log.With("session", s.ID, "region", s.Region)

	err := work(ctx)
	m.mu.Lock()
	if err == nil && ctx.Err() == nil {
		s.state = Ready
		if touch {
			s.lastUsed = m.now()
		}
		m.mu.Unlock()
		log.Info("session ready", "exit_ip", s.ExitIP)
		close(s.ready)
		return
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		err = errors.New("ended while starting")
	} else if err == nil {
		err = ctx.Err()
	}
	s.state = Failed
	s.err = err.Error()
	if m.sessions[s.ID] == s {
		delete(m.sessions, s.ID)
	}
	m.mu.Unlock()
	log.Warn("session not started", "err", err)
	if cerr := m.teardown(s, false); cerr != nil {
		log.Error("cleaning up session", "err", cerr)
	}
	close(s.ready)
}

func publicIPv4(addrs []string) string {
	for _, a := range addrs {
		ip, err := netip.ParseAddr(a)
		if err == nil && ip.Is4() && !ip.IsPrivate() {
			return a
		}
	}
	return ""
}

func (m *Manager) provision(ctx context.Context, s *Session, image string, log *slog.Logger) error {
	exit, err := wg.NewKeypair()
	if err != nil {
		return err
	}
	vm, err := wg.NewKeypair()
	if err != nil {
		return err
	}
	inst, err := m.ln.Create(ctx, linode.CreateOpts{
		Region:   s.Region,
		Type:     m.cfg.Type,
		Image:    image,
		Label:    s.name(),
		Tags:     []string{m.cfg.Tag},
		UserData: wg.ExitUserData(exit, vm.Public),
	})
	if err != nil {
		return fmt.Errorf("creating Linode: %w", err)
	}
	ip := publicIPv4(inst.IPv4)
	m.mu.Lock()
	s.LinodeID = inst.ID
	s.ExitIP = ip
	m.mu.Unlock()
	if ip == "" {
		return fmt.Errorf("linode %d has no public IPv4 address", inst.ID)
	}
	log.Info("linode created", "linode", inst.ID, "exit_ip", ip)
	if err := m.ln.Boot(ctx, inst.ID, "linode/grub2"); err != nil {
		return fmt.Errorf("booting Linode: %w", err)
	}
	if err := m.launch(ctx, s.name(), map[string]string{
		"user.wireguard":      wg.VMConfig(vm, exit.Public, ip),
		"user.session-region": s.Region,
		"user.session-linode": strconv.Itoa(inst.ID),
	}); err != nil {
		return fmt.Errorf("launching VM: %w", err)
	}
	log.Info("vm launched")
	return m.awaitTunnel(ctx, s.name(), ip)
}

// awaitTunnel waits until the VM reaches the internet through the exit, as
// exitIP.
func (m *Manager) awaitTunnel(ctx context.Context, name, ip string) error {
	if ip == "" {
		return errors.New("the exit has no public IPv4 address")
	}
	var last error
	for {
		out, err := m.vms.Run(ctx, name,
			[]string{"/run/current-system/sw/bin/curl", "-fsS", "--max-time", "5", m.cfg.IPCheckURL})
		if err == nil && strings.TrimSpace(out) == ip {
			return nil
		}
		if err == nil {
			err = fmt.Errorf("VM reaches the internet as %q, not through the exit %s", strings.TrimSpace(out), ip)
		}
		last = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("not ready after %s: %v", m.cfg.ReadyTimeout, last)
		case <-time.After(5 * time.Second):
		}
	}
}

// teardown ends a session: its MCP connections, its Linode and its VM. With
// keep (and Config.Downloads), that happens in the background (retire):
// downloads under way finish, then the Linode goes, then the downloads are
// stored, then the VM goes. Without (a session that never started), at
// once.
func (m *Manager) teardown(s *Session, keep bool) error {
	s.mu.Lock()
	for name, c := range s.clients {
		c.cs.Close()
		delete(s.clients, name)
	}
	s.mu.Unlock()
	if keep && m.cfg.Downloads != nil {
		if m.claim(s.name()) {
			go m.retire(s.name(), s.LinodeID)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	return m.deleteHalves(ctx, s.name(), s.LinodeID)
}

func (m *Manager) deleteHalves(ctx context.Context, vm string, linodeID int) error {
	var errs []error
	if linodeID != 0 {
		if err := m.ln.Delete(ctx, linodeID); err != nil {
			errs = append(errs, fmt.Errorf("deleting Linode %d: %w", linodeID, err))
		}
	}
	if err := m.vms.Delete(ctx, vm); err != nil {
		errs = append(errs, fmt.Errorf("deleting VM %s: %w", vm, err))
	}
	return errors.Join(errs...)
}

// claim marks a VM as being retired; false if it already is.
func (m *Manager) claim(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.retiring[name] {
		return false
	}
	m.retiring[name] = true
	return true
}

// retire waits for downloads under way in the VM, deletes its Linode (0:
// none), stores the downloads and deletes the VM, whether or not the export
// worked. The caller has claimed it.
func (m *Manager) retire(name string, linodeID int) {
	defer func() {
		m.mu.Lock()
		delete(m.retiring, name)
		m.mu.Unlock()
	}()
	log := m.log.With("vm", name)
	id := strings.TrimPrefix(name, namePrefix)
	if linodeID != 0 {
		m.settle(name, log)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		err := m.ln.Delete(ctx, linodeID)
		cancel()
		if err != nil {
			log.Error("deleting Linode", "linode", linodeID, "err", err)
		}
	}
	sum, err := m.export(name, id)
	if err != nil {
		log.Error("keeping the session's downloads", "err", err, "files", sum.Files)
	} else if sum.Files > 0 {
		log.Info("kept the session's downloads", "files", sum.Files, "bytes", sum.Bytes, "prefix", id+"/")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := m.vms.Delete(ctx, name); err != nil {
		log.Error("deleting VM", "err", err)
	}
}

func (m *Manager) export(name, id string) (downloads.Summary, error) {
	ctx, cancel := context.WithTimeout(context.Background(), downloads.Timeout)
	defer cancel()
	var stderr bytes.Buffer
	p, err := m.vms.Start(name, []string{"/bin/sh", "-c",
		`[ -d "$1" ] || exit 0; cd "$1" && exec /run/current-system/sw/bin/tar -cf - .`,
		"sh", m.cfg.DownloadsDir}, &limitedWriter{w: &stderr, n: 4096})
	if err != nil {
		return downloads.Summary{}, fmt.Errorf("starting tar: %w", err)
	}
	defer p.Stdin.Close()
	sum, err := downloads.Export(ctx, m.cfg.Downloads, id, p.Stdout)
	if err != nil {
		return sum, fmt.Errorf("%w (tar: %s)", err, strings.TrimSpace(stderr.String()))
	}
	return sum, nil
}

// limitedWriter keeps the first n bytes written to it.
type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		l.n -= k
		_, _ = l.w.Write(p[:k])
	}
	return len(p), nil
}

// End ends a session. One still starting stops where it is, and bringUp
// deletes what exists of it. Whatever fails to delete, Reconcile deletes
// later.
func (m *Manager) End(id string) error {
	m.mu.Lock()
	s, ok := m.sessions[id]
	var state State
	if ok {
		state = s.state
	}
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("no session %s", id)
	}
	m.log.Info("ending session", "session", id, "state", state)
	if state == Starting {
		s.cancel()
		<-s.ready
		m.mu.Lock()
		state = s.state
		m.mu.Unlock()
		if state != Ready { // bringUp tore it down
			return nil
		}
	}
	m.mu.Lock()
	if m.sessions[id] != s {
		m.mu.Unlock()
		return nil // ended by someone else meanwhile
	}
	delete(m.sessions, id)
	m.mu.Unlock()
	return m.teardown(s, true)
}

// List returns every session, oldest first.
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, m.info(s))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// Reconcile brings the session list in line with the Linodes and VMs that
// exist: it adopts pairs it does not know (after a restart), deletes halves
// without their other half, ends sessions whose half has gone, and ends idle
// sessions.
func (m *Manager) Reconcile(ctx context.Context) error {
	lins, err := m.ln.Instances(ctx, m.cfg.Tag)
	if err != nil {
		return fmt.Errorf("listing Linodes: %w", err)
	}
	vms, err := m.vms.List(ctx)
	if err != nil {
		return fmt.Errorf("listing VMs: %w", err)
	}
	linByID := map[string]linode.Instance{}
	for _, l := range lins {
		if id, ok := strings.CutPrefix(l.Label, namePrefix); ok {
			linByID[id] = l
		}
	}
	vmByID := map[string]incusvm.VM{}
	for _, v := range vms {
		if id, ok := strings.CutPrefix(v.Name, namePrefix); ok {
			vmByID[id] = v
		}
	}

	now := m.now()
	var end, adopted []*Session
	var orphanLinodes []linode.Instance
	var orphanVMs []string

	m.mu.Lock()
	grace := m.cfg.OrphanGrace
	if !m.reconciled {
		grace = 0
		m.reconciled = true
	}
	for id, l := range linByID {
		// A session being retired still has its Linode until its downloads
		// have finished; it is not to be adopted.
		if _, known := m.sessions[id]; known || m.retiring[namePrefix+id] {
			continue
		}
		if v, ok := vmByID[id]; ok {
			// A pair this pod did not start (it restarted): it may still be
			// coming up, so it is checked like a new session before it
			// counts as ready. Its idle clock carries on from the VM.
			m.log.Info("adopting session", "session", id, "linode", l.ID)
			lastUsed := now
			if t, err := time.Parse(time.RFC3339, v.Config[lastUsedKey]); err == nil {
				lastUsed = t
			}
			s := &Session{ID: id, Region: l.Region, LinodeID: l.ID, ExitIP: publicIPv4(l.IPv4),
				Created: l.Created.Time, lastUsed: lastUsed, persisted: lastUsed, state: Starting,
				ready: make(chan struct{}), clients: map[string]*client{}}
			ctx2, cancel := context.WithTimeout(context.Background(), m.cfg.ReadyTimeout)
			s.cancel = cancel
			s.bringUpCtx = ctx2
			m.sessions[id] = s
			adopted = append(adopted, s)
		} else if now.Sub(l.Created.Time) > grace {
			orphanLinodes = append(orphanLinodes, l)
		}
	}
	for id, v := range vmByID {
		if _, known := m.sessions[id]; !known && !m.retiring[v.Name] && now.Sub(v.Created) > grace {
			orphanVMs = append(orphanVMs, v.Name)
		}
	}
	for id, s := range m.sessions {
		if s.state != Ready {
			continue
		}
		_, hasLinode := linByID[id]
		_, hasVM := vmByID[id]
		switch {
		case !hasLinode || !hasVM:
			m.log.Warn("session lost a half", "session", id, "linode", hasLinode, "vm", hasVM)
		case now.Sub(s.lastUsed) > m.cfg.IdleTimeout:
			m.log.Info("session idle", "session", id, "last_used", s.lastUsed)
		default:
			continue
		}
		delete(m.sessions, id)
		end = append(end, s)
	}
	m.mu.Unlock()

	for _, s := range adopted {
		go m.bringUp(s.bringUpCtx, s, false, func(ctx context.Context) error {
			return m.awaitTunnel(ctx, s.name(), s.ExitIP)
		})
	}

	var errs []error
	for _, s := range end {
		errs = append(errs, m.teardown(s, true))
	}
	for _, l := range orphanLinodes {
		m.log.Warn("deleting orphan Linode", "linode", l.ID, "label", l.Label)
		errs = append(errs, m.ln.Delete(ctx, l.ID))
	}
	for _, name := range orphanVMs {
		m.log.Warn("deleting orphan VM", "vm", name)
		// It may hold downloads: a pod that restarted while a session ended,
		// or a session whose Linode went.
		if m.cfg.Downloads != nil {
			if m.claim(name) {
				go m.retire(name, 0)
			}
			continue
		}
		errs = append(errs, m.vms.Delete(ctx, name))
	}
	return errors.Join(errs...)
}

// Run reconciles every interval until ctx ends.
func (m *Manager) Run(ctx context.Context, interval time.Duration) {
	for {
		if err := m.Reconcile(ctx); err != nil {
			m.log.Error("reconcile", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// Call calls a tool of one of the session VM's MCP servers.
func (m *Manager) Call(ctx context.Context, id, server, tool string, args map[string]any) (*mcp.CallToolResult, error) {
	m.mu.Lock()
	s, ok := m.sessions[id]
	var state State
	persist := ""
	if ok {
		state = s.state
		if state == Ready {
			now := m.now()
			s.lastUsed = now
			if now.Sub(s.persisted) >= persistEvery {
				s.persisted = now
				persist = now.UTC().Format(time.RFC3339)
			}
		}
	}
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("no session %s; start_session makes one", id)
	}
	if persist != "" {
		// Best effort: a lost write only means a restart restarts the idle
		// clock a little early.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := m.vms.SetConfig(ctx, s.name(), lastUsedKey, persist); err != nil {
				m.log.Warn("recording last use", "session", id, "err", err)
			}
		}()
	}
	if state != Ready {
		return nil, fmt.Errorf("session %s is %s, not ready yet", id, state)
	}
	if _, ok := m.cfg.Servers[server]; !ok {
		return nil, fmt.Errorf("no MCP server %q", server)
	}
	for attempt := 0; ; attempt++ {
		cs, err := m.client(ctx, s, server)
		if err != nil {
			return nil, fmt.Errorf("connecting to %s in session %s: %w", server, id, err)
		}
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err == nil || attempt > 0 || !errors.Is(err, mcp.ErrConnectionClosed) {
			return res, err
		}
		m.dropClient(s, server, cs)
	}
}

func (m *Manager) dropClient(s *Session, server string, cs *mcp.ClientSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.clients[server]; ok && c.cs == cs {
		delete(s.clients, server)
		c.cs.Close()
		c.proc.Stdin.Close()
	}
}

// client returns the session's connection to one MCP server in its VM,
// starting the server over Incus exec if there is none.
func (m *Manager) client(ctx context.Context, s *Session, server string) (*mcp.ClientSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.clients[server]; ok {
		select {
		case <-c.proc.Done:
			c.cs.Close()
			delete(s.clients, server)
		default:
			return c.cs, nil
		}
	}
	stderr := &logWriter{log: m.log.With("session", s.ID, "server", server)}
	proc, err := m.vms.Start(s.name(), m.cfg.Servers[server], stderr)
	if err != nil {
		return nil, err
	}
	cl := mcp.NewClient(&mcp.Implementation{Name: "browser-sessions", Version: "1"}, nil)
	cs, err := cl.Connect(ctx, &mcp.IOTransport{Reader: proc.Stdout, Writer: proc.Stdin}, nil)
	if err != nil {
		proc.Stdin.Close()
		return nil, err
	}
	s.clients[server] = &client{cs: cs, proc: proc}
	return cs, nil
}

// logWriter logs a stdio MCP server's standard error, line by line.
type logWriter struct {
	log *slog.Logger
	mu  sync.Mutex
	buf []byte
}

func (w *logWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := strings.IndexByte(string(w.buf), '\n')
		if i < 0 {
			break
		}
		w.log.Info("stderr", "line", string(w.buf[:i]))
		w.buf = w.buf[i+1:]
	}
	if len(w.buf) > 4096 {
		w.log.Info("stderr", "line", string(w.buf))
		w.buf = w.buf[:0]
	}
	return len(p), nil
}

// Regions lists the regions a session can start in.
func (m *Manager) Regions(ctx context.Context) ([]Region, error) {
	r, _, err := m.regions(ctx)
	return r, err
}

// The session VMs' addresses on lydia's bsbr0, which has no DHCP
// (modules/virtualisation/incus-browser-sessions.nix): 10.231.0.10 to .250.
const (
	bridgePrefix = "10.231.0."
	firstHost    = 10
	lastHost     = 250
)

// launch launches a VM with a free bridge address as user.ipv4, which the
// VM sets on its NIC at boot.
func (m *Manager) launch(ctx context.Context, name string, config map[string]string) error {
	m.launchMu.Lock()
	defer m.launchMu.Unlock()
	vms, err := m.vms.List(ctx)
	if err != nil {
		return err
	}
	used := map[string]bool{}
	for _, v := range vms {
		used[v.Config["user.ipv4"]] = true
	}
	for h := firstHost; h <= lastHost; h++ {
		addr := bridgePrefix + strconv.Itoa(h)
		if !used[addr] {
			config["user.ipv4"] = addr
			return m.vms.Launch(ctx, name, config)
		}
	}
	return fmt.Errorf("no free address on the bridge")
}

// settleScript waits, up to 10 minutes, until no Chromium download is under
// way (*.crdownload) in the download folder and it and Playwright's
// in-progress downloads (/tmp/playwright-artifacts-*) have stopped growing
// for 10 s. The Linode, which the downloads come through, goes after it.
const settleScript = `d=$1; prev=-1; same=0
for _ in $(seq 120); do
  if ! ls "$d"/*.crdownload >/dev/null 2>&1; then
    now=$(du -sb "$d" /tmp/playwright-artifacts-* 2>/dev/null | awk '{s += $1} END {print s + 0}')
    if [ "$now" = "$prev" ]; then same=$((same + 1)); else same=0; fi
    [ "$same" -ge 2 ] && exit 0
    prev=$now
  fi
  sleep 5
done
echo "downloads still under way after 10 minutes" >&2
exit 1`

// settle lets downloads under way in the VM finish (settleScript). Errors
// are logged: the session ends anyway.
func (m *Manager) settle(name string, log *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 11*time.Minute)
	defer cancel()
	if _, err := m.vms.Run(ctx, name, []string{"/bin/sh", "-c",
		"PATH=/run/current-system/sw/bin\n" + settleScript, "sh", m.cfg.DownloadsDir}); err != nil {
		log.Warn("waiting for downloads to finish", "err", err)
	}
}
