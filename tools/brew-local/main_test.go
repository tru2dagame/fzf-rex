package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestArchiveIsDeterministicAndVerified(t *testing.T) {
	dir := t.TempDir()
	binary, readme := filepath.Join(dir, "fzf-rex"), filepath.Join(dir, "README.md")
	payload := []byte{'G', 'o', 0, 255, '\n'}
	if err := os.WriteFile(binary, payload, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(readme, []byte("local documentation\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path, digest, err := archive(filepath.Join(dir, "cache"), binary, readme, "0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(first)
	if digest != hex.EncodeToString(sum[:]) {
		t.Fatal("archive digest does not cover packaged bytes")
	}
	secondPath, secondDigest, err := archive(filepath.Join(dir, "cache"), binary, readme, "0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	second, _ := os.ReadFile(secondPath)
	if path != secondPath || digest != secondDigest || !bytes.Equal(first, second) {
		t.Fatal("unchanged input produced a different archive")
	}
	zipped, err := gzip.NewReader(bytes.NewReader(first))
	if err != nil {
		t.Fatal(err)
	}
	defer zipped.Close()
	tarred := tar.NewReader(zipped)
	for _, expected := range []struct {
		name    string
		mode    int64
		content []byte
	}{{"fzf-rex", 0755, payload}, {"README.md", 0644, []byte("local documentation\n")}} {
		header, err := tarred.Next()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(tarred)
		if err != nil {
			t.Fatal(err)
		}
		if header.Name != expected.name || header.Mode != expected.mode || !bytes.Equal(content, expected.content) {
			t.Fatalf("incorrect archive member: %#v %q", header, content)
		}
	}
	if _, err := tarred.Next(); err != io.EOF {
		t.Fatalf("unexpected additional member: %v", err)
	}
}

func TestFormulaUsesEncodedFileURLAndNoBuildRuntime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache with spaces", `binary "name" #{unsafe}`+"\n.tar.gz")
	contents := formula(path, strings.Repeat("a", 64), "0.2.0")
	if !strings.HasPrefix(contents, marker) {
		t.Fatal("missing ownership marker")
	}
	var encoded string
	for _, line := range strings.Split(contents, "\n") {
		if strings.HasPrefix(line, "  url ") {
			var err error
			encoded, err = strconv.Unquote(strings.TrimPrefix(line, "  url "))
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	parsed, err := url.Parse(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "file" || parsed.Path != path || strings.Contains(encoded, "#{") {
		t.Fatalf("unsafe/incorrect local URL: %q", encoded)
	}
	for _, forbidden := range []string{`depends_on "go"`, `depends_on "python"`, "=> :build", "go build", "ignore-dependencies"} {
		if strings.Contains(contents, forbidden) {
			t.Fatalf("formula unexpectedly contains %q", forbidden)
		}
	}
	for _, required := range []string{`depends_on "fzf"`, `bin.install "fzf-rex"`, `pkgshare.install "README.md"`, `--rex-version`, `--filter=beta`} {
		if !strings.Contains(contents, required) {
			t.Fatalf("missing formula behavior: %s", required)
		}
	}
}

func TestFormulaOwnershipProtectsForeignFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Formula", "fzf-rex.rb")
	if err := writeFormula(path, marker+"first\n"); err != nil {
		t.Fatal(err)
	}
	if err := writeFormula(path, marker+"second\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("unrelated formula\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeFormula(path, marker+"replacement\n"); err == nil {
		t.Fatal("replaced a foreign formula")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "unrelated formula\n" {
		t.Fatal("foreign formula changed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "foreign.rb")
	if err := os.WriteFile(target, []byte(marker+"symlink target\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := writeFormula(path, marker+"replacement\n"); err == nil {
		t.Fatal("followed a formula symlink")
	}
}

func TestLegacyLinkMigrationOnlyChangesOwnedLink(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".local", "bin", "fzf-rex")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	binary, installed := filepath.Join(home, "checkout", "bin", "fzf-rex"), filepath.Join(home, "brew", "bin", "fzf-rex")
	if err := os.Symlink(binary, path); err != nil {
		t.Fatal(err)
	}
	if err := migrateLink(home, binary, installed); err != nil {
		t.Fatal(err)
	}
	target, _ := os.Readlink(path)
	if target != installed {
		t.Fatalf("unexpected migrated target: %s", target)
	}
	if err := migrateLink(home, binary, installed); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(home, "other", "fzf-rex")
	if err := os.Symlink(foreign, path); err != nil {
		t.Fatal(err)
	}
	if err := migrateLink(home, binary, installed); err != nil {
		t.Fatal(err)
	}
	target, _ = os.Readlink(path)
	if target != foreign {
		t.Fatal("replaced unrelated symlink")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("user file"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLink(home, binary, installed); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "user file" {
		t.Fatal("replaced unrelated regular file")
	}
}
