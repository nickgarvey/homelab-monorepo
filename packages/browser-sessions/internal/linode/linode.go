// Package linode is the part of the Linode API v4 that browser-sessions
// uses: regions, private images, and creating, booting, listing and deleting
// instances.
package linode

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const DefaultBaseURL = "https://api.linode.com/v4"

// Client calls the Linode API with a personal access token.
type Client struct {
	Token   string
	BaseURL string
	HTTP    *http.Client
}

// New returns a client for the public API.
func New(token string) *Client {
	return &Client{Token: token, BaseURL: DefaultBaseURL, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

// Time is a Linode timestamp: UTC, without a zone.
type Time struct{ time.Time }

func (t *Time) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil || s == "" {
		return err
	}
	for _, layout := range []string{"2006-01-02T15:04:05", time.RFC3339Nano} {
		if v, err := time.Parse(layout, s); err == nil {
			t.Time = v.UTC()
			return nil
		}
	}
	return fmt.Errorf("linode: unrecognised time %q", s)
}

type Region struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Country      string   `json:"country"`
	Status       string   `json:"status"`
	Capabilities []string `json:"capabilities"`
}

// Has reports whether the region has a capability, such as "Metadata".
func (r Region) Has(capability string) bool {
	for _, c := range r.Capabilities {
		if strings.EqualFold(c, capability) {
			return true
		}
	}
	return false
}

type ImageRegion struct {
	Region string `json:"region"`
	Status string `json:"status"`
}

type Image struct {
	ID      string        `json:"id"`
	Label   string        `json:"label"`
	Status  string        `json:"status"`
	Created Time          `json:"created"`
	Regions []ImageRegion `json:"regions"`
}

type Instance struct {
	ID      int      `json:"id"`
	Label   string   `json:"label"`
	Region  string   `json:"region"`
	Status  string   `json:"status"`
	IPv4    []string `json:"ipv4"`
	Tags    []string `json:"tags"`
	Created Time     `json:"created"`
}

// APIError is an error response from the API.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("linode API: HTTP %d: %s", e.Status, e.Body)
}

// NotFound reports whether err is a 404 from the API.
func NotFound(err error) bool {
	ae, ok := err.(*APIError)
	return ok && ae.Status == http.StatusNotFound
}

func (c *Client) do(ctx context.Context, method, path string, filter, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	if filter != nil {
		f, err := json.Marshal(filter)
		if err != nil {
			return err
		}
		req.Header.Set("X-Filter", string(f))
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &APIError{Status: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

// list fetches every page of a paginated collection.
func list[T any](ctx context.Context, c *Client, path string, filter any) ([]T, error) {
	var all []T
	for page := 1; ; page++ {
		var resp struct {
			Data  []T `json:"data"`
			Pages int `json:"pages"`
		}
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		if err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s%spage=%d&page_size=500", path, sep, page), filter, nil, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Data...)
		if page >= resp.Pages {
			return all, nil
		}
	}
}

func (c *Client) Regions(ctx context.Context) ([]Region, error) {
	return list[Region](ctx, c, "/regions", nil)
}

// PrivateImages lists the account's own images.
func (c *Client) PrivateImages(ctx context.Context) ([]Image, error) {
	return list[Image](ctx, c, "/images", map[string]any{"is_public": false})
}

// Instances lists the instances carrying tag.
func (c *Client) Instances(ctx context.Context, tag string) ([]Instance, error) {
	return list[Instance](ctx, c, "/linode/instances", map[string]any{"tags": tag})
}

func (c *Client) Instance(ctx context.Context, id int) (Instance, error) {
	var in Instance
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/linode/instances/%d", id), nil, nil, &in)
	return in, err
}

type CreateOpts struct {
	Region   string
	Type     string
	Image    string
	Label    string
	Tags     []string
	UserData string
}

// Create makes an instance from an image without booting it, so its kernel
// can be set first (Boot). The root password is random and never used: the
// API requires one.
func (c *Client) Create(ctx context.Context, o CreateOpts) (Instance, error) {
	pw := make([]byte, 30)
	if _, err := rand.Read(pw); err != nil {
		return Instance{}, err
	}
	body := map[string]any{
		"region":    o.Region,
		"type":      o.Type,
		"image":     o.Image,
		"label":     o.Label,
		"tags":      o.Tags,
		"root_pass": "Aa1-" + base64.RawURLEncoding.EncodeToString(pw),
		"booted":    false,
		"metadata":  map[string]string{"user_data": base64.StdEncoding.EncodeToString([]byte(o.UserData))},
	}
	var in Instance
	err := c.do(ctx, http.MethodPost, "/linode/instances", nil, body, &in)
	return in, err
}

// Boot sets the kernel of the instance's configuration profile and boots it.
// Our images bring their own GRUB, so the kernel is linode/grub2.
func (c *Client) Boot(ctx context.Context, id int, kernel string) error {
	var cfgs struct {
		Data []struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/linode/instances/%d/configs", id), nil, nil, &cfgs); err != nil {
		return err
	}
	if len(cfgs.Data) == 0 {
		return fmt.Errorf("linode %d has no configuration profile", id)
	}
	cfg := cfgs.Data[0].ID
	if err := c.do(ctx, http.MethodPut, fmt.Sprintf("/linode/instances/%d/configs/%d", id, cfg), nil,
		map[string]any{"kernel": kernel}, nil); err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, fmt.Sprintf("/linode/instances/%d/boot", id), nil,
		map[string]any{"config_id": cfg}, nil)
}

// Delete deletes an instance; one already gone is not an error.
func (c *Client) Delete(ctx context.Context, id int) error {
	err := c.do(ctx, http.MethodDelete, fmt.Sprintf("/linode/instances/%d", id), nil, nil, nil)
	if NotFound(err) {
		return nil
	}
	return err
}
