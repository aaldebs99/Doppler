package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSplitNUL_SortsDeduplicatesAndDropsEmptyEntries(t *testing.T) {
	got := splitNUL("dir/b.go\x00a.go\x00\x00a.go\x00")

	if want := []string{"a.go", "dir/b.go"}; !slices.Equal(got, want) {
		t.Errorf("splitNUL() = %q, want %q", got, want)
	}
}

func TestExtension(t *testing.T) {
	for _, tc := range []struct {
		path string
		want string
	}{
		{path: "cmd/doppler/main.go", want: "go"},
		{path: "internal/Upper.GO", want: "go"},
		{path: "a/b/c_test.go", want: "go"},
		{path: "dir.d/Makefile", want: ""},
		{path: ".gitignore", want: ""},
		{path: "trailing.", want: ""},
		{path: "docs/ratchets.md", want: "md"},
	} {
		if got := Extension(tc.path); got != tc.want {
			t.Errorf("Extension(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestRead_NamesTheMissingFile(t *testing.T) {
	fsys := fstest.MapFS{"present.toml": &fstest.MapFile{Data: []byte("x = 1\n")}}

	got, err := Read(fsys, "present.toml")
	if err != nil || got != "x = 1\n" {
		t.Errorf("Read(present) = %q, %v; want the content and no error", got, err)
	}
	_, err = Read(fsys, "Dockerfile")
	if err == nil || !strings.Contains(err.Error(), "Dockerfile") {
		t.Errorf("Read(missing) error = %v, want one naming Dockerfile", err)
	}
}

// TestListFiles runs the real git against a scratch repository: the listing is what every
// line-based ratchet trusts, so it is checked end to end rather than through a fake.
func TestListFiles_ListsTrackedAndUntrackedButNotIgnoredOrSymlinks(t *testing.T) {
	root := t.TempDir()
	git := exec.CommandContext(t.Context(), "git", "init", "--quiet")
	git.Dir = root
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	for name, content := range map[string]string{
		".gitignore":    "ignored.go\n",
		"a.go":          "package a\n",
		"ignored.go":    "package a\n",
		"sub/b.go":      "package sub\n",
		"with space.go": "package a\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("a.go", filepath.Join(root, "link.go")); err != nil {
		t.Fatal(err)
	}

	got, err := ListFiles(t.Context(), root)
	if err != nil {
		t.Fatalf("ListFiles() error = %v", err)
	}

	want := []string{".gitignore", "a.go", "sub/b.go", "with space.go"}
	if !slices.Equal(got, want) {
		t.Errorf("ListFiles() = %q, want %q", got, want)
	}
}

func TestRoot_IsTheTopLevelOfTheEnclosingRepository(t *testing.T) {
	root, err := Root(t.Context())
	if err != nil {
		t.Fatalf("Root() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "tools", "xtask", "go.mod")); err != nil {
		t.Errorf("Root() = %q, which does not contain tools/xtask/go.mod: %v", root, err)
	}
}
