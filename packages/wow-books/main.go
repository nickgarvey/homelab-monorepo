// wow-books serves the WoW Forever bank alt's financial statements (ait epic
// nix-AM1s1): the income statement, balance sheet and statement of cash
// flows by day, week or month. The books are a Beancount ledger that
// `wow-trade books --upload` puts in the RGW bucket wow-books; Beancount
// checks it (bean-check) and books it (bean-query), and this program adds
// up the booked postings and serves the pages. It loads the ledger again
// whenever the object changes, and keeps the last good one when a new one
// fails the check. TLS and the login are a Caddy sidecar's.
package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
	_ "time/tzdata"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

//go:embed templates/*.html
var templateFiles embed.FS

// Source is where the ledger is read from; Version changes when its
// content may have.
type Source interface {
	Version(ctx context.Context) (string, error)
	Read(ctx context.Context) ([]byte, error)
}

type fileSource string

func (f fileSource) Version(context.Context) (string, error) {
	st, err := os.Stat(string(f))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d-%d", st.ModTime().UnixNano(), st.Size()), nil
}

func (f fileSource) Read(context.Context) ([]byte, error) { return os.ReadFile(string(f)) }

type s3Source struct {
	client      *s3.Client
	bucket, key string
}

func (s s3Source) Version(ctx context.Context) (string, error) {
	out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &s.bucket, Key: &s.key})
	if err != nil {
		return "", err
	}
	return aws.ToString(out.ETag), nil
}

func (s s3Source) Read(ctx context.Context) ([]byte, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &s.key})
	if err != nil {
		return nil, err
	}
	defer out.Body.Close()
	return io.ReadAll(io.LimitReader(out.Body, 256<<20))
}

func newS3Source(ctx context.Context, bucket, key string) (Source, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion("default"))
	if err != nil {
		return nil, fmt.Errorf("AWS config: %w", err)
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.UsePathStyle = true
		// Checksums only when an operation requires one, as every RGW
		// client here does (k8s/manifests/pages/README.md).
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return s3Source{client, bucket, key}, nil
}

// server holds the latest good books.
type server struct {
	src   Source
	tools Tools
	loc   *time.Location
	tmpl  *template.Template
	now   func() time.Time

	books     atomic.Pointer[Books]
	refreshMu sync.Mutex // one refresh at a time: the ticker's or a POST /refresh
	mu        sync.Mutex // guards version and loadErr
	version   string
	loadErr   string
}

// refresh loads the ledger when its version changed.
func (s *server) refresh(ctx context.Context) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	v, err := s.src.Version(ctx)
	s.mu.Lock()
	same := err == nil && v == s.version
	s.mu.Unlock()
	if same {
		return
	}
	var src []byte
	if err == nil {
		src, err = s.src.Read(ctx)
	}
	var l *Ledger
	if err == nil {
		l, err = loadLedger(ctx, s.tools, src)
	}
	var b *Books
	if err == nil {
		b, err = newBooks(l)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.loadErr = err.Error()
		// Remember the version so a bad ledger is checked once, not every poll.
		if v != "" {
			s.version = v
		}
		log.Printf("loading the ledger: %v", err)
		return
	}
	s.books.Store(b)
	s.version, s.loadErr = v, ""
	log.Printf("loaded the ledger: %d transactions, generated %s", len(b.Txns), b.Generated.Format(time.RFC3339))
}

func (s *server) lastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadErr
}

func (s *server) watch(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.refresh(ctx)
		}
	}
}

func main() {
	addr := flag.String("listen", ":8080", "address to serve the pages on (the Caddy sidecar proxies to it)")
	healthAddr := flag.String("health-listen", "", "also serve /healthz and /readyz alone on this address, for probes when --listen is loopback")
	file := flag.String("file", "", "read the ledger from this file instead of the bucket")
	bucket := flag.String("bucket", "wow-books", "RGW bucket holding the ledger (credentials from the AWS_* environment)")
	key := flag.String("key", "books.beancount", "object key of the ledger")
	every := flag.Duration("poll", 2*time.Minute, "how often to look for a new ledger")
	tz := flag.String("tz", "America/Los_Angeles", "time zone that decides what today is (the ledger's dates are in it)")
	check := flag.String("bean-check", "bean-check", "Beancount's bean-check")
	query := flag.String("bean-query", "bean-query", "Beancount's bean-query")
	flag.Parse()

	loc, err := time.LoadLocation(*tz)
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	var src Source = fileSource(*file)
	if *file == "" {
		if src, err = newS3Source(ctx, *bucket, *key); err != nil {
			log.Fatal(err)
		}
	}
	s, err := newServer(src, Tools{*check, *query}, loc, time.Now)
	if err != nil {
		log.Fatal(err)
	}
	s.refresh(ctx)
	go s.watch(ctx, *every)
	if *healthAddr != "" {
		health := &http.Server{Addr: *healthAddr, Handler: s.healthRoutes(), ReadHeaderTimeout: 10 * time.Second}
		go func() { log.Fatal(health.ListenAndServe()) }()
	}
	log.Printf("serving on %s", *addr)
	srv := &http.Server{Addr: *addr, Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second}
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func newServer(src Source, tools Tools, loc *time.Location, now func() time.Time) (*server, error) {
	tmpl, err := template.ParseFS(templateFiles, "templates/*.html")
	if err != nil {
		return nil, err
	}
	return &server{src: src, tools: tools, loc: loc, tmpl: tmpl, now: now}, nil
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleStatements)
	mux.HandleFunc("GET /detail", s.handleDetail)
	mux.HandleFunc("POST /refresh", s.handleRefresh)
	s.addHealth(mux)
	return mux
}

// handleRefresh looks for a new ledger now rather than at the next poll; the
// upload calls it. It needs no login: it takes no input, and the ledger still
// comes only from the bucket, which only the upload user can write.
func (s *server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	// Not the request's context: a load cancelled half way would be
	// remembered as a bad ledger and not tried again.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
	defer cancel()
	s.refresh(ctx)
	if e := s.lastError(); e != "" {
		http.Error(w, e, http.StatusInternalServerError)
		return
	}
	if b := s.books.Load(); b != nil {
		fmt.Fprintf(w, "loaded the ledger generated %s\n", b.Generated.Format(time.RFC3339))
	}
}

// healthRoutes are the probes alone.
func (s *server) healthRoutes() http.Handler {
	mux := http.NewServeMux()
	s.addHealth(mux)
	return mux
}

func (s *server) addHealth(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if s.books.Load() == nil {
			http.Error(w, "no ledger loaded yet", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ok\n")
	})
}
