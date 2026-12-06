// Package docs keeps the fetched text. Each fetch run of a source writes the
// documents it found new or changed as one Parquet part,
// docs/source=<s>/part-<stamp>.parquet; nothing is overwritten, so an edited
// post is a new row with a new hash and the old revision stays. Which hash
// each document had last is in state/docs-<source>.json, with the source's
// own fetch cursor.
package docs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/parquet-go/parquet-go"

	"homelab/wow-corpus/internal/blob"
)

// Doc is one document: a forum post, an article.
type Doc struct {
	Source    string    `parquet:"source"`
	Key       string    `parquet:"key"` // stable across revisions
	Hash      string    `parquet:"hash"`
	URL       string    `parquet:"url"`
	Title     string    `parquet:"title"`
	Author    string    `parquet:"author"`
	Role      string    `parquet:"role"` // staff, player, editorial
	Published time.Time `parquet:"published,timestamp(millisecond)"`
	Updated   time.Time `parquet:"updated,timestamp(millisecond)"`
	FetchedAt time.Time `parquet:"fetched_at,timestamp(millisecond)"`
	Text      string    `parquet:"text,zstd"`
}

// HashOf is a document's content hash: title and text.
func HashOf(title, text string) string {
	s := sha256.Sum256([]byte(title + "\x00" + text))
	return hex.EncodeToString(s[:])[:16]
}

// State is a source's state file.
type State struct {
	Hashes map[string]string `json:"hashes"` // key -> last hash
	Cursor json.RawMessage   `json:"cursor,omitempty"`
}

func stateKey(source string) string { return "state/docs-" + source + ".json" }

// LoadState reads a source's state; missing is empty.
func LoadState(ctx context.Context, st blob.Store, source string) (*State, error) {
	s := &State{Hashes: map[string]string{}}
	b, err := st.Get(ctx, stateKey(source))
	if errors.Is(err, blob.ErrNotFound) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, err
	}
	if s.Hashes == nil {
		s.Hashes = map[string]string{}
	}
	return s, nil
}

// Batch collects a run's documents.
type Batch struct {
	Source string
	State  *State
	Docs   []Doc
}

// Add keeps d if it is new or changed; it reports whether it did.
func (b *Batch) Add(d Doc) bool {
	d.Source = b.Source
	d.Hash = HashOf(d.Title, d.Text)
	if strings.TrimSpace(d.Text) == "" || b.State.Hashes[d.Key] == d.Hash {
		return false
	}
	b.State.Hashes[d.Key] = d.Hash
	b.Docs = append(b.Docs, d)
	return true
}

// Flush writes the batch's part (if any) and then the state with cursor, so
// a crash between the two refetches, never skips; with no documents and the
// same cursor it writes nothing. It returns the part key.
func (b *Batch) Flush(ctx context.Context, st blob.Store, cursor any, now time.Time) (string, error) {
	part := ""
	if len(b.Docs) > 0 {
		var buf bytes.Buffer
		w := parquet.NewGenericWriter[Doc](&buf, parquet.Compression(&parquet.Zstd))
		if _, err := w.Write(b.Docs); err != nil {
			return "", err
		}
		if err := w.Close(); err != nil {
			return "", err
		}
		sum := sha256.Sum256(buf.Bytes())
		part = fmt.Sprintf("docs/source=%s/part-%s-%s.parquet", b.Source, now.UTC().Format("20060102T150405Z"), hex.EncodeToString(sum[:4]))
		if err := st.Put(ctx, part, buf.Bytes(), "application/vnd.apache.parquet"); err != nil {
			return "", err
		}
		b.Docs = nil
	}
	c, err := json.Marshal(cursor)
	if err != nil {
		return "", err
	}
	if part == "" && bytes.Equal(c, b.State.Cursor) {
		return "", nil // nothing changed
	}
	b.State.Cursor = c
	sb, err := json.Marshal(b.State)
	if err != nil {
		return "", err
	}
	return part, st.Put(ctx, stateKey(b.Source), sb, "application/json")
}

// Parts lists every docs part, oldest first within a source.
func Parts(ctx context.Context, st blob.Store) ([]string, error) {
	keys, err := st.List(ctx, "docs/")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, k := range keys {
		if strings.HasSuffix(k, ".parquet") {
			out = append(out, k)
		}
	}
	return out, nil
}

// ReadPart reads a part.
func ReadPart(ctx context.Context, st blob.Store, key string) ([]Doc, error) {
	b, err := st.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	return parquet.Read[Doc](bytes.NewReader(b), int64(len(b)))
}
