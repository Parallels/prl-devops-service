package common

// Path containment for anything that maps a caller-supplied path onto the
// catalog's storage root. The local provider used to answer this question with
// strings.HasPrefix(dest, root), which fails twice over: `..` survives
// filepath.Join and Clean, so root/../etc/passwd stays inside the prefix, and a
// sibling directory (root + "-evil") shares that prefix and passes.
//
// The rule here is the one that actually holds: clean the path, resolve whatever
// symlinks exist, and only then ask filepath.Rel whether the result is still under
// the root. Callers get an error instead of a surprising location.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrNoRoot: the provider was asked to serve from a directory it was never given.
	ErrNoRoot = errors.New("catalog storage root is not configured")

	// ErrUnsafeName: a file or folder name that is not a plain name.
	ErrUnsafeName = errors.New("not a safe file or folder name")

	// ErrOutsideRoot: the request resolves above the configured root.
	ErrOutsideRoot = errors.New("path resolves outside the catalog root")

	// ErrIsRoot: the operation targets the root itself, which would take the whole
	// catalog with it.
	ErrIsRoot = errors.New("operation on the catalog root itself is refused")
)

// IsSafeBasename reports whether name can be a single file name inside a folder.
// Anything carrying a separator, a traversal or a NUL is out: the names this
// guards come from a manifest row, and one bad row must not become an arbitrary
// path.
func IsSafeBasename(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}

	if strings.ContainsRune(name, filepath.Separator) || strings.ContainsRune(name, '/') ||
		strings.ContainsRune(name, '\\') || strings.ContainsRune(name, 0) {
		return false
	}

	return filepath.Base(name) == name
}

// IsSafePathSegment reports whether value may appear as one segment of an
// identity taken from a URL. Stricter than IsSafeBasename on purpose: these values
// also end up in log lines, filenames and route parameters, so only the characters
// catalog identifiers are actually built from are allowed.
func IsSafePathSegment(value string) bool {
	if !IsSafeBasename(value) {
		return false
	}

	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '-', r == '_':
		default:
			return false
		}
	}

	return true
}

// JoinUnderRoot builds root/elements... and proves it stays inside root. Empty
// elements are skipped so a caller does not have to pre-filter optional parts.
func JoinUnderRoot(root string, elements ...string) (string, error) {
	if root == "" {
		return "", ErrNoRoot
	}

	parts := make([]string, 0, len(elements)+1)
	parts = append(parts, root)

	for _, element := range elements {
		if element == "" {
			continue
		}

		parts = append(parts, element)
	}

	target := filepath.Clean(filepath.Join(parts...))

	return target, EnsureWithinRoot(root, target)
}

// ResolveWithinRoot resolves path relative to root and returns the single
// absolute file it names.
//
// A path is trusted only as far as the root goes: an absolute path inside the root
// is accepted, an absolute path outside it is refused, and a relative one is
// treated as below the root rather than as below whatever directory the process
// happens to have started in — that fallback is how a catalog ends up reading a
// directory nobody pointed it at.
//
// name must be a plain file name. Splitting it from path is what makes the check
// mean something: joining an unvalidated name onto an already-absolute path is how
// traversal gets back in.
func ResolveWithinRoot(root, path, name string) (string, error) {
	if root == "" {
		return "", ErrNoRoot
	}

	if !IsSafeBasename(name) {
		return "", ErrUnsafeName
	}

	candidate := filepath.Clean(filepath.Join(path, name))
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Clean(filepath.Join(root, candidate))
	}

	return candidate, EnsureWithinRoot(root, candidate)
}

// EnsureWithinRoot proves target lives at or below root, following symlinks on
// whatever part of each path exists. Checking the text of a path is not enough:
// a link inside the root can point anywhere on the machine, and the text still
// reads as if it had not moved.
func EnsureWithinRoot(root, target string) error {
	if root == "" {
		return ErrNoRoot
	}

	resolvedRoot, err := resolveExisting(root)
	if err != nil {
		return err
	}

	resolvedTarget, err := resolveExisting(target)
	if err != nil {
		return err
	}

	return contain(resolvedRoot, resolvedTarget)
}

// RejectIfRoot refuses an operation whose target is the root itself, which for a
// folder delete is the whole catalog.
func RejectIfRoot(root, target string) error {
	if root == "" {
		return ErrNoRoot
	}

	resolvedRoot, err := resolveExisting(root)
	if err != nil {
		return err
	}

	resolvedTarget, err := resolveExisting(target)
	if err != nil {
		return err
	}

	if resolvedRoot == resolvedTarget {
		return ErrIsRoot
	}

	return nil
}

// contain is the whole answer: relative to root, the target either stays below it
// or it does not. filepath.Rel already cleans the result, so a leading `..` is the
// only way out, and an absolute result means the two are on different volumes.
func contain(root, target string) error {
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return ErrOutsideRoot
	}

	if relative == "." || relative == "" {
		return nil
	}

	if filepath.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return ErrOutsideRoot
	}

	return nil
}

// resolveExisting evaluates symlinks for the deepest existing part of path.
//
// EvalSymlinks refuses outright when any component is missing, and half the calls
// here are about files that do not exist yet — an upload's destination, a folder
// about to be created. So walk up to the first component that is there, resolve
// that, and hang the rest of the path off it. A link created later cannot be
// checked either way, which is why the directory it lands in is 0750 and owned by
// the operator, not world-writable.
func resolveExisting(path string) (string, error) {
	probe := filepath.Clean(path)

	for {
		if _, err := os.Lstat(probe); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}

		parent := filepath.Dir(probe)
		if parent == probe {
			// Nothing along this path exists; there are no symlinks to follow.
			return filepath.Clean(path), nil
		}

		probe = parent
	}

	resolved, err := filepath.EvalSymlinks(probe)
	if err != nil {
		return "", err
	}

	remainder, err := filepath.Rel(probe, filepath.Clean(path))
	if err != nil {
		return "", ErrOutsideRoot
	}

	if remainder == "." {
		return resolved, nil
	}

	return filepath.Clean(filepath.Join(resolved, remainder)), nil
}
