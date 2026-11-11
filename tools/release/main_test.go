package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArchiveDeterminismAndContents(t *testing.T) {
	directory := t.TempDir()
	binary, readme := filepath.Join(directory, "binary"), filepath.Join(directory, "docs")
	if err := os.WriteFile(binary, []byte{'G', 'o', 0, 255, '\n'}, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(readme, []byte("release documentation\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, archiveName("0.3.0", "arm64"))
	digest, err := archive(path, binary, readme)
	if err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(first)
	if digest != hex.EncodeToString(sum[:]) {
		t.Fatal("checksum does not cover the archive bytes")
	}
	if err := os.Chtimes(binary, time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	secondDigest, err := archive(path, binary, readme)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := os.ReadFile(path)
	if secondDigest != digest || !bytes.Equal(first, second) {
		t.Fatal("timestamp-independent inputs produced different release bytes")
	}
	zipped, err := gzip.NewReader(bytes.NewReader(first))
	if err != nil {
		t.Fatal(err)
	}
	defer zipped.Close()
	if !zipped.ModTime.IsZero() || zipped.Name != "" || zipped.Comment != "" || zipped.OS != 255 {
		t.Fatalf("gzip includes variable metadata: %#v", zipped.Header)
	}
	tarred := tar.NewReader(zipped)
	for _, expected := range []struct {
		name string
		mode int64
		data []byte
	}{{"fzf-rex", 0755, []byte{'G', 'o', 0, 255, '\n'}}, {"README.md", 0644, []byte("release documentation\n")}} {
		header, err := tarred.Next()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tarred)
		if err != nil {
			t.Fatal(err)
		}
		if header.Name != expected.name || header.Mode != expected.mode || !bytes.Equal(data, expected.data) ||
			header.Uid != 0 || header.Gid != 0 || header.Uname != "" || header.Gname != "" || !header.ModTime.Equal(time.Unix(0, 0)) {
			t.Fatalf("unexpected archive member: %#v, %q", header, data)
		}
	}
	if _, err := tarred.Next(); err != io.EOF {
		t.Fatalf("unexpected additional archive member: %v", err)
	}
}

func TestReadVersionAndTagValidation(t *testing.T) {
	for _, test := range []struct {
		name, source, tag, version string
		valid                      bool
	}{
		{"explicit", `package main; const version = "0.3.0"`, "v0.3.0", "0.3.0", true},
		{"no-tag", "package main; const version = `1.12.34`", "", "1.12.34", true},
		{"wrong-tag", `package main; const version = "0.3.0"`, "v0.3.1", "0.3.0", false},
		{"no-prefix", `package main; const version = "0.3.0"`, "0.3.0", "0.3.0", false},
		{"prerelease", `package main; const version = "0.3.0-rc.1"`, "", "", false},
		{"leading-zero", `package main; const version = "01.3.0"`, "", "", false},
		{"computed", `package main; const version = "0.3." + "0"`, "", "", false},
		{"missing", `package main; const unrelated = "0.3.0"`, "", "", false},
		{"variable", `package main; var version = "0.3.0"`, "", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "main.go")
			if err := os.WriteFile(path, []byte(test.source), 0600); err != nil {
				t.Fatal(err)
			}
			version, err := readVersion(path)
			if err == nil {
				err = validateTag(version, test.tag)
			}
			if (err == nil) != test.valid || (test.valid && version != test.version) {
				t.Fatalf("version=%q, error=%v, expected valid=%v", version, err, test.valid)
			}
		})
	}
}

func formulaArtifacts() []artifact {
	return []artifact{
		{arch: "arm64", name: archiveName("0.3.0", "arm64"), digest: strings.Repeat("a", 64)},
		{arch: "amd64", name: archiveName("0.3.0", "amd64"), digest: strings.Repeat("b", 64)},
	}
}

func TestFormulaUsesActualArchitectureAssetsWithoutBuildRuntime(t *testing.T) {
	formula, err := renderFormula("0.3.0", formulaArtifacts())
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		formulaMarker, `version "0.3.0"`, `depends_on :macos`, `depends_on "fzf"`,
		"on_arm do\n    url \"" + repository + "/releases/download/v0.3.0/" + archiveName("0.3.0", "arm64") + "\"\n    sha256 \"" + strings.Repeat("a", 64) + "\"",
		"on_intel do\n    url \"" + repository + "/releases/download/v0.3.0/" + archiveName("0.3.0", "amd64") + "\"\n    sha256 \"" + strings.Repeat("b", 64) + "\"",
		`bin.install "fzf-rex"`, `pkgshare.install "README.md"`, `--rex-version`, `--filter=beta`, `alias fzf='fzf-rex'`, `--rex-zsh`,
	} {
		if !strings.Contains(formula, required) {
			t.Fatalf("formula missing %q", required)
		}
	}
	for _, forbidden := range []string{`depends_on "go"`, `depends_on "python"`, "=> :build", "go build", "file://", "latest/download"} {
		if strings.Contains(formula, forbidden) {
			t.Fatalf("formula unexpectedly contains %q", forbidden)
		}
	}
	for _, artifacts := range [][]artifact{
		formulaArtifacts()[:1],
		{formulaArtifacts()[0], formulaArtifacts()[0]},
		{{arch: "arm64", name: archiveName("0.3.0", "arm64"), digest: "placeholder"}, formulaArtifacts()[1]},
	} {
		if _, err := renderFormula("0.3.0", artifacts); err == nil {
			t.Fatal("invalid artifact set generated a formula")
		}
	}
}

func TestFormulaCheckNeverChangesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Formula", "fzf-rex.rb")
	old := []byte(formulaMarker + "old release\n")
	new := []byte(formulaMarker + "new release\n")
	if err := applyFormula(path, old, false); err != nil {
		t.Fatal(err)
	}
	if err := applyFormula(path, old, true); err != nil {
		t.Fatal(err)
	}
	if err := applyFormula(path, new, true); err == nil {
		t.Fatal("mismatched formula passed check mode")
	}
	data, _ := os.ReadFile(path)
	if !bytes.Equal(data, old) {
		t.Fatal("check mode changed the formula")
	}
	if err := applyFormula(path, new, false); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if !bytes.Equal(data, new) {
		t.Fatal("prepare mode did not update the formula")
	}
	if err := os.WriteFile(path, []byte("foreign formula\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := applyFormula(path, new, false); err == nil {
		t.Fatal("replaced a formula owned by another tool")
	}
}

func TestBuildEnvironmentDoesNotInheritCompilerOverrides(t *testing.T) {
	environment := buildEnvironment([]string{
		"PATH=/bin", "HOME=/home/test", "GOFLAGS=-race", "GOENV=/private/goenv", "GOTOOLCHAIN=auto",
		"GOROOT=/another/compiler", "GOTOOLDIR=/another/tools", "GOCOMPILEDEBUG=bad", "GOARCH=amd64",
		"GOEXPERIMENT=bad", "GOARM64=v9.0", "CGO_ENABLED=1", "CGO_CFLAGS=-bad", "CC=bad", "GCCGO=bad",
	}, "arm64")
	values := make(map[string]string)
	for _, entry := range environment {
		key, value, _ := strings.Cut(entry, "=")
		if _, duplicate := values[key]; duplicate {
			t.Fatalf("duplicate environment setting %q", key)
		}
		values[key] = value
	}
	for key, value := range map[string]string{
		"PATH": "/bin", "HOME": "/home/test", "GOFLAGS": "", "GOENV": "off", "GOWORK": "off",
		"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOSUMDB": "off", "CGO_ENABLED": "0",
		"GOOS": "darwin", "GOARCH": "arm64", "GOAMD64": "v1", "GOARM64": "v8.0", "GOEXPERIMENT": "",
	} {
		if values[key] != value {
			t.Fatalf("%s=%q, expected %q", key, values[key], value)
		}
	}
	for _, key := range []string{"GOROOT", "GOTOOLDIR", "GOCOMPILEDEBUG", "CGO_CFLAGS", "CC", "GCCGO"} {
		if _, present := values[key]; present {
			t.Fatalf("inherited compiler override %q", key)
		}
	}
}

func TestGeneratedFilesRefuseSymlinkDestinations(t *testing.T) {
	directory := t.TempDir()
	owned, link := filepath.Join(directory, "other"), filepath.Join(directory, "formula")
	if err := os.WriteFile(owned, []byte("preserve me"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(owned, link); err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(link, []byte("replacement")); err == nil {
		t.Fatal("atomic writer replaced a symlink destination")
	}
	if err := applyFormula(link, []byte(formulaMarker), false); err == nil {
		t.Fatal("formula writer replaced a symlink destination")
	}
	if _, err := archive(link, owned, owned); err == nil {
		t.Fatal("archive writer replaced a symlink destination")
	}
	data, _ := os.ReadFile(owned)
	if string(data) != "preserve me" {
		t.Fatal("symlink target was changed")
	}
}
