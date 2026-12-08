package linode

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClient(t *testing.T) {
	var log []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		body, _ := io.ReadAll(r.Body)
		log = append(log, strings.TrimSpace(fmt.Sprintf("%s %s %s %s", r.Method, r.URL.Path, r.Header.Get("X-Filter"), body)))
		switch {
		case r.URL.Path == "/linode/instances" && r.Method == http.MethodGet:
			page := r.URL.Query().Get("page")
			fmt.Fprintf(w, `{"data":[{"id":%s,"label":"bs-%s","created":"2026-12-07T10:00:00"}],"pages":2}`, page, page)
		case r.URL.Path == "/linode/instances" && r.Method == http.MethodPost:
			fmt.Fprint(w, `{"id":7,"ipv4":["203.0.113.7"]}`)
		case r.URL.Path == "/linode/instances/7/configs":
			fmt.Fprint(w, `{"data":[{"id":70}]}`)
		case r.URL.Path == "/linode/instances/8":
			w.WriteHeader(404)
			fmt.Fprint(w, `{"errors":[{"reason":"Not found"}]}`)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()
	c := &Client{Token: "tok", BaseURL: srv.URL, HTTP: srv.Client()}
	ctx := context.Background()

	insts, err := c.Instances(ctx, "browser-sessions")
	if err != nil {
		t.Fatal(err)
	}
	if len(insts) != 2 || insts[1].Label != "bs-2" || insts[0].Created.Hour() != 10 {
		t.Errorf("instances = %+v", insts)
	}
	if log[0] != `GET /linode/instances {"tags":"browser-sessions"}` {
		t.Errorf("request = %q", log[0])
	}

	log = nil
	in, err := c.Create(ctx, CreateOpts{Region: "de-fra-2", Type: "g6-nanode-1", Image: "private/2",
		Label: "bs-x", Tags: []string{"browser-sessions"}, UserData: "A=1\n"})
	if err != nil || in.ID != 7 {
		t.Fatalf("create: %v %+v", err, in)
	}
	var body map[string]any
	_ = json.Unmarshal([]byte(strings.SplitN(log[0], " ", 4)[3]), &body)
	md := body["metadata"].(map[string]any)["user_data"].(string)
	if ud, _ := base64.StdEncoding.DecodeString(md); string(ud) != "A=1\n" || body["booted"] != false {
		t.Errorf("create body = %v", body)
	}

	log = nil
	if err := c.Boot(ctx, 7, "linode/grub2"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /linode/instances/7/configs",
		`PUT /linode/instances/7/configs/70  {"kernel":"linode/grub2"}`,
		`POST /linode/instances/7/boot  {"config_id":70}`,
	}
	if strings.Join(log, "|") != strings.Join(want, "|") {
		t.Errorf("boot requests:\n%s\nwant\n%s", strings.Join(log, "\n"), strings.Join(want, "\n"))
	}

	if err := c.Delete(ctx, 8); err != nil {
		t.Errorf("deleting a missing instance: %v", err)
	}
}
