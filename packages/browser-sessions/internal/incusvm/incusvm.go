// Package incusvm launches, lists, runs commands in and deletes the
// ephemeral browser-session VMs in lydia's browser-sessions Incus project
// (modules/virtualisation/incus-browser-sessions.nix).
package incusvm

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
)

// ImageAlias is the image lydia keeps pointed at the newest browser-session
// build.
const ImageAlias = "browser-session"

// Client is a connection to Incus as the browser-sessions certificate, which
// is trusted for the one project only.
type Client struct {
	srv incus.InstanceServer
}

// Connect connects to the Incus API at url (https://host:8443).
func Connect(url, certPEM, keyPEM, project string) (*Client, error) {
	srv, err := incus.ConnectIncus(url, &incus.ConnectionArgs{
		TLSClientCert: certPEM,
		TLSClientKey:  keyPEM,
		UserAgent:     "browser-sessions",
	})
	if err != nil {
		return nil, err
	}
	return &Client{srv: srv.UseProject(project)}, nil
}

// VM is a session VM as Incus reports it.
type VM struct {
	Name    string
	Status  string
	Config  map[string]string
	Created time.Time
}

func notFound(err error) bool { return api.StatusErrorCheck(err, http.StatusNotFound) }

// List returns the project's VMs.
func (c *Client) List(ctx context.Context) ([]VM, error) {
	insts, err := c.srv.GetInstances(api.InstanceTypeVM)
	if err != nil {
		return nil, err
	}
	vms := make([]VM, 0, len(insts))
	for _, in := range insts {
		vms = append(vms, VM{Name: in.Name, Status: in.Status, Config: in.Config, Created: in.CreatedAt})
	}
	return vms, nil
}

// Launch creates and starts an ephemeral VM from the browser-session image.
// config holds user.* keys, such as user.wireguard.
func (c *Client) Launch(ctx context.Context, name string, config map[string]string) error {
	op, err := c.srv.CreateInstance(api.InstancesPost{
		Name: name,
		Type: api.InstanceTypeVM,
		Source: api.InstanceSource{
			Type:  "image",
			Alias: ImageAlias,
		},
		InstancePut: api.InstancePut{
			Config:    config,
			Ephemeral: true,
		},
		Start: true,
	})
	if err != nil {
		return err
	}
	return op.WaitContext(ctx)
}

// Delete stops a VM, which deletes it, being ephemeral, and deletes it
// outright if it was left stopped. A VM already gone is not an error.
func (c *Client) Delete(ctx context.Context, name string) error {
	op, err := c.srv.UpdateInstanceState(name, api.InstanceStatePut{Action: "stop", Force: true, Timeout: -1}, "")
	if err == nil {
		err = op.WaitContext(ctx)
	}
	if err != nil && !notFound(err) && !strings.Contains(err.Error(), "already stopped") {
		return err
	}
	for i := 0; i < 30; i++ {
		_, _, err := c.srv.GetInstance(name)
		if notFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		time.Sleep(time.Second)
	}
	op, err = c.srv.DeleteInstance(name)
	if notFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return op.WaitContext(ctx)
}

// Run runs a command in the VM as root and returns its standard output. A
// nonzero exit status is an error that carries the standard error.
func (c *Client) Run(ctx context.Context, name string, command []string) (string, error) {
	var stdout, stderr bytes.Buffer
	done := make(chan bool)
	op, err := c.srv.ExecInstance(name, api.InstanceExecPost{
		Command:   command,
		WaitForWS: true,
	}, &incus.InstanceExecArgs{
		Stdin:    bytes.NewReader(nil),
		Stdout:   &stdout,
		Stderr:   &stderr,
		DataDone: done,
	})
	if err != nil {
		return "", err
	}
	if err := op.WaitContext(ctx); err != nil {
		return "", err
	}
	select {
	case <-done:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if rc, ok := op.Get().Metadata["return"].(float64); ok && rc != 0 {
		return stdout.String(), fmt.Errorf("%s: exit status %d: %s", command[0], int(rc), strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// Process is a long-running command in a VM with its standard input and
// output, as a stdio MCP server needs.
type Process struct {
	Stdout io.ReadCloser
	Stdin  io.WriteCloser
	// Done is closed when the command has exited.
	Done <-chan struct{}
}

// Start runs command in the VM, its standard error going to stderr. Closing
// Stdin ends it: the MCP servers exit at the end of their input.
func (c *Client) Start(name string, command []string, stderr io.Writer) (*Process, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	dataDone := make(chan bool)
	op, err := c.srv.ExecInstance(name, api.InstanceExecPost{
		Command:   command,
		WaitForWS: true,
	}, &incus.InstanceExecArgs{
		Stdin:    inR,
		Stdout:   outW,
		Stderr:   stderr,
		DataDone: dataDone,
	})
	if err != nil {
		inR.Close()
		outW.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		err := op.Wait()
		select {
		case <-dataDone:
		case <-time.After(5 * time.Second):
		}
		if err == nil {
			err = io.EOF
		}
		outW.CloseWithError(err)
		inR.Close()
		close(done)
	}()
	return &Process{Stdout: outR, Stdin: inW, Done: done}, nil
}

// SetConfig sets one config key of a VM.
func (c *Client) SetConfig(ctx context.Context, name, key, value string) error {
	inst, etag, err := c.srv.GetInstance(name)
	if err != nil {
		return err
	}
	put := inst.Writable()
	put.Config[key] = value
	op, err := c.srv.UpdateInstance(name, put, etag)
	if err != nil {
		return err
	}
	return op.WaitContext(ctx)
}

// Host is what lydia has free for new session VMs.
type Host struct {
	// MemAvailable is the host's MemAvailable (Incus reports used memory as
	// total minus it).
	MemAvailable uint64
	// PoolFree is the free space of the storage pool the VMs' disks are on.
	PoolFree uint64
}

// Resources reads the host's free memory and pool's free space. A
// certificate restricted to one project may read both.
func (c *Client) Resources(ctx context.Context, pool string) (Host, error) {
	res, err := c.srv.GetServerResources()
	if err != nil {
		return Host{}, fmt.Errorf("reading host resources: %w", err)
	}
	p, err := c.srv.GetStoragePoolResources(pool)
	if err != nil {
		return Host{}, fmt.Errorf("reading storage pool %s: %w", pool, err)
	}
	h := Host{MemAvailable: res.Memory.Total - res.Memory.Used}
	if p.Space.Total > p.Space.Used {
		h.PoolFree = p.Space.Total - p.Space.Used
	}
	return h, nil
}

// MemoryUsage is how much host memory a VM uses now. found is false when
// there is no such VM. A VM's memory is allocated as the guest touches it,
// so a new VM uses much less than its limit.
func (c *Client) MemoryUsage(ctx context.Context, name string) (usage uint64, found bool, err error) {
	st, _, err := c.srv.GetInstanceState(name)
	if notFound(err) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if st.Memory.Usage < 0 {
		return 0, true, nil
	}
	return uint64(st.Memory.Usage), true, nil
}
