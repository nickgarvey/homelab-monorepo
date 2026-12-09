package downloads

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"testing"
)

type mapStore map[string]string

func (m mapStore) Put(_ context.Context, key string, body io.Reader) error {
	b, err := io.ReadAll(body)
	m[key] = string(b)
	return err
}

func TestExport(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(name, body string, typ byte) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0o644, Typeflag: typ})
		_, _ = tw.Write([]byte(body))
	}
	add("./", "", tar.TypeDir)
	add("./a.txt", "hello", tar.TypeReg)
	add("./dir/b.bin", "12345678", tar.TypeReg)
	add("./c.zip.crdownload", "part", tar.TypeReg)
	add("../escape", "no", tar.TypeReg)
	add("./link", "", tar.TypeSymlink)
	_ = tw.Close()

	st := mapStore{}
	sum, err := Export(context.Background(), st, "s1", &buf)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Files != 2 || sum.Bytes != 13 || len(st) != 2 || st["s1/a.txt"] != "hello" || st["s1/dir/b.bin"] != "12345678" {
		t.Errorf("summary %+v, stored %v", sum, st)
	}
}
