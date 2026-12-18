// The RGW bucket wow-books: the master copy of what the books are built from
// (plans/, saves/, estimated.jsonl, book-gaps.json) and the books themselves.
// The same files under ~/.local/share/wow-trade are a cache of it.
// wow-saves (modules/desktop/wow/books.nix) uploads each game save.
package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	booksBucket = "wow-books"
	booksObject = "books.beancount"
	// booksProfile is the RGW user wow-books-upload in ~/.aws/credentials,
	// with access to this bucket only.
	booksProfile = "wow-books"

	// rgwEndpoint is the Ceph RGW S3 endpoint.
	rgwEndpoint = "https://rgw.home.garvey.sh"
)

// bucketS3 runs `aws s3` as the bucket's user and returns its output.
func bucketS3(args ...string) (string, error) {
	cmd := exec.Command("aws", append([]string{"--endpoint-url", rgwEndpoint, "s3"}, args...)...)
	cmd.Env = append(os.Environ(), "AWS_PROFILE="+booksProfile, "AWS_DEFAULT_REGION=default",
		"AWS_REQUEST_CHECKSUM_CALCULATION=when_required")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("aws s3 %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}

func bucketURL(object string) string { return "s3://" + booksBucket + "/" + object }

func uploadBooks(path, object, contentType string) error {
	_, err := bucketS3("cp", "--only-show-errors", "--content-type", contentType, path, bucketURL(object))
	return err
}

// pushPlans uploads the plan files the bucket lacks. Best effort: the next
// plan or books run uploads what this one could not. Plans in another directory
// ($WOW_TRADE_PLANS) are trials and stay out of the bucket.
func pushPlans() {
	if os.Getenv("WOW_TRADE_PLANS") != "" {
		return
	}
	if _, err := bucketS3("sync", "--only-show-errors", "--size-only", plansDir(), bucketURL("plans/")); err != nil {
		fmt.Fprintf(os.Stderr, "plans not uploaded: %v\n", err)
	}
}

// pullBooksData brings the local plans, estimates and gaps up to the bucket's.
// One missing there is an error: without its gaps file the books would start
// over with a wrong opening.
func pullBooksData() error {
	pushPlans()
	if _, err := bucketS3("sync", "--only-show-errors", "--size-only", bucketURL("plans/"), plansDir()); err != nil {
		return err
	}
	for _, p := range []string{gapsPath(), estimatesPath()} {
		if _, err := bucketS3("cp", "--only-show-errors", bucketURL(filepath.Base(p)), p); err != nil {
			return err
		}
	}
	return nil
}

// lastName is the last name in an `aws s3 ls` listing, which is in name order.
func lastName(listing string) string {
	lines := strings.Split(strings.TrimSpace(listing), "\n")
	f := strings.Fields(lines[len(lines)-1])
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1]
}

// useNewestSave unpacks the bucket's newest game save (saves/YYYY/MM/<UTC
// time>.tar.zst, paths relative to WTF/Account) and points journalator and
// wow-addons at it for the rest of this process. cleanup removes it.
func useNewestSave() (cleanup func(), err error) {
	object := "saves/"
	for strings.HasSuffix(object, "/") {
		out, err := bucketS3("ls", bucketURL(object))
		if err != nil {
			return nil, err
		}
		name := lastName(out)
		if name == "" {
			return nil, fmt.Errorf("nothing in %s", bucketURL(object))
		}
		object += name
	}
	dir, err := os.MkdirTemp("", "wow-save-")
	if err != nil {
		return nil, err
	}
	cleanup = func() { os.RemoveAll(dir) }
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	file := filepath.Join(dir, "save.tar.zst")
	if _, err = bucketS3("cp", "--only-show-errors", bucketURL(object), file); err != nil {
		return nil, err
	}
	account := filepath.Join(dir, "WTF", "Account")
	// wow-addons takes a directory for the game's only with its AddOns folder.
	for _, d := range []string{account, filepath.Join(dir, "Interface", "AddOns")} {
		if err = os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	if out, terr := exec.Command("tar", "--zstd", "-xf", file, "-C", account).CombinedOutput(); terr != nil {
		err = fmt.Errorf("unpacking %s: %v: %s", object, terr, strings.TrimSpace(string(out)))
		return nil, err
	}
	fmt.Fprintf(os.Stderr, "books from the save %s\n", object)
	os.Setenv("JOURNALATOR_WOW_DIR", dir)
	os.Setenv("WOW_DIR", dir)
	return cleanup, nil
}
