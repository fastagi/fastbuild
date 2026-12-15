// Package projectdocs finds and reads the guidance a FastBuild project keeps on disk: the authority
// maps in its AGENTS.md files and the documents, contracts, and skills those maps point to. The
// files belong to the checkout, so what an agent reads always matches the project's own version.
//
// Reading is confined to documentation: a fixed set of roots, a fixed set of text extensions, and
// no path that leaves the project, directly or through a symbolic link.
package projectdocs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// IndexPath is the documentation entry point, relative to the project root.
const IndexPath = "docs/README.md"

const (
	// maxDocumentBytes bounds one readable document.
	maxDocumentBytes = 4 << 20
	// DefaultLines and MaxLines bound one Read window.
	DefaultLines = 400
	MaxLines     = 2000
)

// ErrNotAllowed reports a path outside the documentation roots.
var ErrNotAllowed = errors.New("path is outside the project's documentation roots")

// Entry is one row of an AGENTS.md authority map.
type Entry struct {
	// Unit is the directory that owns the map: "." for the repository root, or a unit such as "api".
	Unit    string `json:"unit"`
	Concern string `json:"concern"`
	// Read is the map's own wording, for rows that name a rule rather than one file.
	Read string `json:"read"`
	// Paths are the linked files and directories that exist, relative to the project root.
	Paths []string `json:"paths"`
	// Missing are linked documents this project does not have, such as scaffold-only guides.
	Missing []string `json:"missing,omitempty"`
	Source  string   `json:"source"`
}

// Document names one readable file.
type Document struct {
	Path  string `json:"path"`
	Title string `json:"title,omitempty"`
}

// Content is a window of a document's lines.
type Content struct {
	Path       string `json:"path"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	TotalLines int    `json:"total_lines"`
	Truncated  bool   `json:"truncated"`
	Text       string `json:"text"`
}

var readableExtensions = map[string]bool{".md": true, ".yaml": true, ".yml": true, ".json": true}

// Allowed reports whether a slash-separated, project-relative path is a document this package may
// read. It is purely lexical; Resolve adds the file-system checks.
func Allowed(relative string) bool {
	if relative == "" || path.IsAbs(relative) || path.Clean(relative) != relative || strings.ContainsRune(relative, '\\') {
		return false
	}
	segments := strings.Split(relative, "/")
	for _, segment := range segments {
		if segment == ".." || segment == "node_modules" || (strings.HasPrefix(segment, ".") && segment != ".agents") {
			return false
		}
	}
	name := segments[len(segments)-1]
	extension := strings.ToLower(path.Ext(name))
	if !readableExtensions[extension] {
		return false
	}
	markdown := extension == ".md"
	unitFile := markdown && (name == "AGENTS.md" || name == "README.md")
	inSkills := func(rest []string) bool {
		return len(rest) > 2 && rest[0] == ".agents" && rest[1] == "skills"
	}
	switch {
	case unitFile:
		return true // a README.md or AGENTS.md documents the directory it sits in
	case len(segments) == 1:
		return markdown
	case segments[0] == "docs":
		return true
	case inSkills(segments):
		return true
	case segments[0] == "api":
		return segments[1] == "docs" || inSkills(segments[1:])
	case segments[0] == "apps" && len(segments) >= 3:
		return segments[2] == "docs" || inSkills(segments[2:])
	case segments[0] == "packages" && len(segments) == 3:
		return markdown || relative == "packages/contracts/openapi.yaml"
	}
	return false
}

// Resolve returns the absolute path of an allowed document. It rejects a path that is not allowed,
// that does not name a regular file, or that a symbolic link carries outside the allowed roots.
func Resolve(root, relative string) (string, error) {
	relative = strings.TrimPrefix(strings.TrimSpace(relative), "./")
	if !Allowed(relative) {
		return "", fmt.Errorf("%w: %q", ErrNotAllowed, relative)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(realRoot, filepath.FromSlash(relative)))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("no document at %q; call docs_list", relative)
		}
		return "", err
	}
	inside, err := filepath.Rel(realRoot, resolved)
	if err != nil || !filepath.IsLocal(inside) || !Allowed(filepath.ToSlash(inside)) {
		return "", fmt.Errorf("%w: %q", ErrNotAllowed, relative)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %q is not a file", ErrNotAllowed, relative)
	}
	if info.Size() > maxDocumentBytes {
		return "", fmt.Errorf("%q is larger than %d bytes", relative, maxDocumentBytes)
	}
	return resolved, nil
}

// Read returns up to maxLines lines of a document starting at startLine (1-based). Zero values
// select the first line and DefaultLines.
func Read(root, relative string, startLine, maxLines int) (*Content, error) {
	if startLine < 0 || maxLines < 0 {
		return nil, errors.New("start_line and max_lines must not be negative")
	}
	resolved, err := Resolve(root, relative)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(resolved)
	if err != nil {
		return nil, err
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return nil, fmt.Errorf("%w: %q is not text", ErrNotAllowed, relative)
	}
	if startLine == 0 {
		startLine = 1
	}
	if maxLines == 0 {
		maxLines = DefaultLines
	}
	if maxLines > MaxLines {
		maxLines = MaxLines
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	total := len(lines)
	if len(raw) == 0 {
		total = 0
	}
	if startLine > total && total > 0 {
		return nil, fmt.Errorf("start_line %d is past the last line (%d)", startLine, total)
	}
	end := min(startLine-1+maxLines, total)
	text := ""
	if total > 0 {
		text = strings.Join(lines[startLine-1:end], "\n")
	}
	return &Content{
		Path: strings.TrimPrefix(strings.TrimSpace(relative), "./"), StartLine: startLine, EndLine: end,
		TotalLines: total, Truncated: end < total, Text: text,
	}, nil
}

// skipDirectories are never documentation and can be large.
var skipDirectories = map[string]bool{"node_modules": true, "dist": true, "build": true, "vendor": true, "tmp": true}

// List returns every readable document, sorted by path.
func List(root string) ([]Document, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	documents := []Document{}
	err = filepath.WalkDir(realRoot, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, relErr := filepath.Rel(realRoot, current)
		if relErr != nil {
			return relErr
		}
		relative = filepath.ToSlash(relative)
		if entry.IsDir() {
			name := entry.Name()
			if relative != "." && (skipDirectories[name] || (strings.HasPrefix(name, ".") && name != ".agents")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !Allowed(relative) {
			return nil // symbolic links are read only through Resolve, which checks their target
		}
		documents = append(documents, Document{Path: relative, Title: title(current)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(documents, func(i, j int) bool { return documents[i].Path < documents[j].Path })
	return documents, nil
}

// title returns a Markdown file's first level-one heading.
func title(file string) string {
	if strings.ToLower(filepath.Ext(file)) != ".md" {
		return ""
	}
	handle, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer handle.Close()
	head := make([]byte, 4096)
	count, err := io.ReadFull(handle, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return ""
	}
	for _, line := range strings.Split(string(head[:count]), "\n") {
		if heading, ok := strings.CutPrefix(line, "# "); ok {
			return strings.TrimSpace(heading)
		}
	}
	return ""
}

var (
	authorityHeading = regexp.MustCompile(`(?m)^##\s+Authority Map\s*$`)
	markdownLink     = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
	separatorRow     = regexp.MustCompile(`^\|?[\s:|-]+\|?$`)
)

// AuthorityMap returns the rows of every "Authority Map" table in the project's AGENTS.md files:
// the root file, then each deployable unit's, in path order. The AGENTS.md files stay the single
// place those rows are written.
func AuthorityMap(root string) ([]Entry, error) {
	sources := []string{"AGENTS.md", "api/AGENTS.md"}
	for _, pattern := range []string{"apps/*/AGENTS.md", "packages/*/AGENTS.md"} {
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
		if err != nil {
			return nil, err
		}
		sort.Strings(matches)
		for _, match := range matches {
			relative, relErr := filepath.Rel(root, match)
			if relErr != nil {
				return nil, relErr
			}
			sources = append(sources, filepath.ToSlash(relative))
		}
	}
	entries := []Entry{}
	for _, source := range sources {
		resolved, err := Resolve(root, source)
		if err != nil {
			continue // a project may have removed a unit
		}
		raw, err := os.ReadFile(resolved)
		if err != nil {
			return nil, err
		}
		entries = append(entries, parseAuthorityMap(root, source, string(raw))...)
	}
	return entries, nil
}

func parseAuthorityMap(root, source, content string) []Entry {
	location := authorityHeading.FindStringIndex(content)
	if location == nil {
		return nil
	}
	unit := path.Dir(source)
	var entries []Entry
	rows := 0
	for _, line := range strings.Split(content[location[1]:], "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			if rows > 0 || strings.HasPrefix(line, "#") {
				break
			}
			continue
		}
		rows++
		if rows == 1 || separatorRow.MatchString(line) {
			continue // header and separator
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) < 2 {
			continue
		}
		read := strings.TrimSpace(strings.Join(cells[1:], "|"))
		entry := Entry{
			Unit: unit, Concern: strings.TrimSpace(cells[0]), Source: source, Paths: []string{},
			Read: markdownLink.ReplaceAllString(read, "$1"),
		}
		for _, link := range markdownLink.FindAllStringSubmatch(read, -1) {
			target, _, _ := strings.Cut(link[2], "#")
			if target == "" || strings.Contains(target, "://") {
				continue
			}
			relative := path.Clean(path.Join(unit, target))
			if !filepath.IsLocal(filepath.FromSlash(relative)) {
				continue
			}
			info, err := os.Stat(filepath.Join(root, filepath.FromSlash(relative)))
			switch {
			case err != nil:
				entry.Missing = append(entry.Missing, relative)
			case info.IsDir():
				entry.Paths = append(entry.Paths, relative+"/")
			default:
				entry.Paths = append(entry.Paths, relative)
			}
		}
		entries = append(entries, entry)
	}
	return entries
}
