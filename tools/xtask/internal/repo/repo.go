// Package repo is repository discovery and file listing: the only place the gates learn what
// exists.
//
// The file set comes from `git ls-files --cached --others --exclude-standard`: tracked files plus
// untracked-but-not-ignored ones. That is exactly "what would be committed", so build output,
// worktrees and anything else .gitignore covers is excluded by the same rule git itself uses.
// There is no hand-maintained skip list to drift, widen, or silently swallow real source.
package repo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Root is the top level of the repository enclosing the current directory, from
// `git rev-parse --show-toplevel`, so the answer does not depend on where in the tree xtask runs.
func Root(ctx context.Context) (string, error) {
	out, err := output(exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel"))
	if err != nil {
		return "", fmt.Errorf("cannot locate the repository root: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// ListFiles is every file git would consider part of the working tree under root: tracked, plus
// untracked-not-ignored.
//
// Paths are repo-relative with "/" separators, sorted and de-duplicated. Entries that are not a
// regular file on disk are dropped: a tracked file deleted in the working tree (it no longer exists
// to measure) and symlinks (so one file is never counted under two paths).
func ListFiles(ctx context.Context, root string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "-c", "core.quotepath=off",
		"ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = root
	out, err := output(cmd)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(splitNUL(out), func(rel string) bool {
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		return err != nil || !info.Mode().IsRegular()
	}), nil
}

// inheritedGitVars are the location variables git exports to hooks. Inside a linked worktree a hook
// gets an absolute GIT_DIR and no GIT_WORK_TREE, which makes git take the CURRENT directory as the
// top level: run from tools/xtask, the gates would scan only their own files and pass. Every git
// command here therefore finds the repository from its working directory alone, as the
// pre-commit framework does.
var inheritedGitVars = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX",
}

// cleanEnv is environ without inheritedGitVars.
func cleanEnv(environ []string) []string {
	return slices.DeleteFunc(environ, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(inheritedGitVars, name)
	})
}

// output runs cmd, with the inherited git location variables removed, and returns its stdout. The
// error carries the command's own stderr, which is the useful part.
func output(cmd *exec.Cmd) (string, error) {
	cmd.Env = cleanEnv(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("`%s` failed: %s", strings.Join(cmd.Args, " "),
				strings.TrimSpace(stderr.String()))
		}
		return "", fmt.Errorf("could not run git (is it installed?): %w", err)
	}
	return string(out), nil
}

// splitNUL splits `git ls-files -z` output into sorted, unique, non-empty paths.
func splitNUL(raw string) []string {
	paths := slices.DeleteFunc(strings.Split(raw, "\x00"), func(p string) bool { return p == "" })
	slices.Sort(paths)
	return slices.Compact(paths)
}

// Read reads a repo-relative file as text, with an error that names the file.
func Read(fsys fs.FS, name string) (string, error) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", name, err)
	}
	return string(data), nil
}

// Extension is the lower-cased extension of a repo-relative path's file name, or "" when it has
// none. Lower-cased so Foo.GO is governed like foo.go: case-insensitive checkouts (macOS, Windows)
// make such a file just as real.
func Extension(rel string) string {
	name := path.Base(rel)
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 || dot == len(name)-1 {
		return ""
	}
	return strings.ToLower(name[dot+1:])
}
