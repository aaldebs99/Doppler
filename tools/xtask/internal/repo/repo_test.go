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

// scratchRepo is a fresh git repository holding a tracked-to-be set of files, an ignored file and a
// symlink, so the listing rules are checked against the real git rather than a fake.
func scratchRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	git := exec.CommandContext(t.Context(), "git", "init", "--quiet")
	git.Dir = root
	git.Env = cleanEnv(os.Environ())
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
	return root
}

func TestCleanEnv_DropsOnlyGitLocationVariables(t *testing.T) {
	environ := []string{
		"LANG=C.UTF-8",
		"GIT_DIR=/elsewhere/.git",
		"GIT_WORK_TREE=/elsewhere",
		"GIT_INDEX_FILE=.git/index",
		"GIT_COMMON_DIR=/elsewhere/.git",
		"GIT_PREFIX=sub/",
		"GIT_DIRECTORY=kept",
		"GIT_EXEC_PATH=/usr/libexec/git-core",
		"GIT_CONFIG_GLOBAL=/dev/null",
	}

	got := cleanEnv(environ)

	want := []string{
		"LANG=C.UTF-8",
		"GIT_DIRECTORY=kept",
		"GIT_EXEC_PATH=/usr/libexec/git-core",
		"GIT_CONFIG_GLOBAL=/dev/null",
	}
	if !slices.Equal(got, want) {
		t.Errorf("cleanEnv() = %q, want %q", got, want)
	}
}

// unsetenv removes key for the rest of the test and restores it afterwards.
func unsetenv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
}

var wantListing = []string{".gitignore", "a.go", "sub/b.go", "with space.go"}

func TestListFiles_ListsTrackedAndUntrackedButNotIgnoredOrSymlinks(t *testing.T) {
	root := scratchRepo(t)

	got, err := ListFiles(t.Context(), root)
	if err != nil {
		t.Fatalf("ListFiles() error = %v", err)
	}

	if !slices.Equal(got, wantListing) {
		t.Errorf("ListFiles() = %q, want %q", got, wantListing)
	}
}

// Git hooks run with GIT_DIR (and in pre-commit GIT_INDEX_FILE) exported. The listing must
// describe root whatever the inherited git variables say.
func TestListFiles_IgnoresInheritedGitEnvironment(t *testing.T) {
	root := scratchRepo(t)
	elsewhere := t.TempDir()
	t.Setenv("GIT_DIR", filepath.Join(elsewhere, "no-such-git-dir"))
	t.Setenv("GIT_WORK_TREE", elsewhere)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(elsewhere, "index"))
	t.Setenv("GIT_COMMON_DIR", elsewhere)
	t.Setenv("GIT_PREFIX", "sub/")

	got, err := ListFiles(t.Context(), root)
	if err != nil {
		t.Fatalf("ListFiles() error = %v", err)
	}

	if !slices.Equal(got, wantListing) {
		t.Errorf("ListFiles() = %q, want %q", got, wantListing)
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

func TestRoot_IgnoresInheritedGitEnvironment(t *testing.T) {
	// The test runs in tools/xtask/internal/repo. An absolute GIT_DIR with no GIT_WORK_TREE (what a
	// hook in a linked worktree sees) makes git treat the current directory as the top level.
	absolute := exec.CommandContext(t.Context(), "git", "rev-parse", "--absolute-git-dir")
	absolute.Env = cleanEnv(os.Environ())
	out, err := absolute.Output()
	if err != nil {
		t.Fatalf("git rev-parse --absolute-git-dir: %v", err)
	}
	for _, tc := range []struct {
		name   string
		gitDir string
	}{
		{name: "absolute GIT_DIR of this repository", gitDir: strings.TrimSpace(string(out))},
		{name: "bogus GIT_DIR", gitDir: filepath.Join(t.TempDir(), "no-such-git-dir")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GIT_DIR", tc.gitDir)
			unsetenv(t, "GIT_WORK_TREE")

			root, err := Root(t.Context())
			if err != nil {
				t.Fatalf("Root() error = %v", err)
			}
			if _, err := os.Stat(filepath.Join(root, "tools", "xtask", "go.mod")); err != nil {
				t.Errorf("Root() = %q, which does not contain tools/xtask/go.mod: %v", root, err)
			}
		})
	}
}
