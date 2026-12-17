package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/parquet-go/parquet-go"

	"homelab/wow-corpus/internal/chunk"
)

// docRow is a row of the docs export: wc_docs with the forum topic id and
// post number taken from the URL, ordered by source, topic and post.
type docRow struct {
	Source     string    `parquet:"source"`
	Key        string    `parquet:"key"`
	URL        string    `parquet:"url"`
	Title      string    `parquet:"title"`
	Role       string    `parquet:"role"`
	Published  time.Time `parquet:"published,timestamp(microsecond)"`
	Text       string    `parquet:"text"`
	TopicID    *int64    `parquet:"topic_id,optional"`
	PostNumber *int32    `parquet:"post_number,optional"`
}

func cmdChunk(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("chunk", flag.ExitOnError)
	docsPath := fs.String("docs", "", "the docs export (Parquet)")
	maxTokens := fs.Int("max-tokens", chunk.MaxTokens, "chunk size")
	fs.Parse(args)
	f, err := os.Open(*docsPath)
	if err != nil {
		return err
	}
	defer f.Close()
	db, err := connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close()

	r := parquet.NewGenericReader[docRow](f)
	defer r.Close()
	var out []chunk.Chunk
	var topic []chunk.Post
	var topicID int64 = -1
	var topicTitle, topicSource string
	endTopic := func() {
		if len(topic) > 0 {
			out = append(out, chunk.Topic(topicSource, fmt.Sprintf("%s:topic:%d", topicSource, topicID), topicTitle, topic, *maxTokens)...)
		}
		topic = nil
	}
	buf := make([]docRow, 4096)
	docs := 0
	for {
		n, err := r.Read(buf)
		for _, d := range buf[:n] {
			docs++
			if d.TopicID == nil {
				out = append(out, chunk.Article(d.Source, d.Key, d.URL, d.Title, d.Role, d.Published, d.Text, *maxTokens)...)
				continue
			}
			if *d.TopicID != topicID || d.Source != topicSource {
				endTopic()
				topicID, topicSource, topicTitle = *d.TopicID, d.Source, d.Title
			}
			num := 0
			if d.PostNumber != nil {
				num = int(*d.PostNumber)
			}
			topic = append(topic, chunk.Post{Key: d.Key, Number: num, Role: d.Role, Published: d.Published, URL: d.URL, Text: d.Text})
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	endTopic()
	slog.Info("chunked", "docs", docs, "chunks", len(out))

	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE new_chunks (LIKE chunks INCLUDING DEFAULTS) ON COMMIT DROP`); err != nil {
		return err
	}
	cols := []string{"id", "source", "topic_key", "url", "title", "published", "roles", "doc_keys", "text", "tokens"}
	_, err = tx.CopyFrom(ctx, pgx.Identifier{"new_chunks"}, cols, pgx.CopyFromSlice(len(out), func(i int) ([]any, error) {
		c := out[i]
		var pub any
		if !c.Published.IsZero() {
			pub = c.Published
		}
		return []any{c.ID, c.Source, c.TopicKey, c.URL, c.Title, pub, c.Roles, c.DocKeys, c.Text, c.Tokens}, nil
	}))
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO chunks (id, source, topic_key, url, title, published, roles, doc_keys, text, tokens)
		SELECT DISTINCT ON (id) id, source, topic_key, url, title, published, roles, doc_keys, text, tokens FROM new_chunks
		ON CONFLICT (id) DO NOTHING`)
	if err != nil {
		return err
	}
	slog.Info("stored", "new", tag.RowsAffected())
	return tx.Commit(ctx)
}
