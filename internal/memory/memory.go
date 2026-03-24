package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	indexFile  = "MEMORY.md"
	dirName   = ".harness/memory"
	separator = "---"
)

type MemoryType string

const (
	TypeUser      MemoryType = "user"
	TypeFeedback  MemoryType = "feedback"
	TypeProject   MemoryType = "project"
	TypeReference MemoryType = "reference"
)

var validTypes = map[MemoryType]bool{
	TypeUser:      true,
	TypeFeedback:  true,
	TypeProject:   true,
	TypeReference: true,
}

type Frontmatter struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Type        MemoryType `json:"type"`
}

type Memory struct {
	Frontmatter
	Filename string `json:"filename"`
	Content  string `json:"content"`
}

// Dir returns the memory directory path for the given project root.
func Dir(projectRoot string) string {
	return filepath.Join(projectRoot, dirName)
}

// IndexPath returns the path to MEMORY.md.
func IndexPath(projectRoot string) string {
	return filepath.Join(Dir(projectRoot), indexFile)
}

// EnsureDir creates the memory directory if it doesn't exist.
func EnsureDir(projectRoot string) error {
	return os.MkdirAll(Dir(projectRoot), 0o755)
}

// ReadIndex reads and returns the contents of MEMORY.md.
func ReadIndex(projectRoot string) (string, error) {
	path := IndexPath(projectRoot)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("reading memory index: %w", err)
	}
	return string(data), nil
}

// ReadFile reads a specific memory file and parses its frontmatter.
func ReadFile(projectRoot, filename string) (*Memory, error) {
	path := filepath.Join(Dir(projectRoot), filename)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading memory file %s: %w", filename, err)
	}

	fm, body, err := parseFrontmatter(string(data))
	if err != nil {
		return nil, err
	}

	return &Memory{
		Frontmatter: *fm,
		Filename:    filename,
		Content:     body,
	}, nil
}

// WriteFile creates or updates a memory file with frontmatter, then rebuilds the index.
func WriteFile(projectRoot string, fm Frontmatter, content string) error {
	if err := validateFrontmatter(fm); err != nil {
		return err
	}
	if err := EnsureDir(projectRoot); err != nil {
		return fmt.Errorf("creating memory directory: %w", err)
	}

	filename := toFilename(fm.Name)
	path := filepath.Join(Dir(projectRoot), filename)

	fileContent := formatFile(fm, content)
	if err := os.WriteFile(path, []byte(fileContent), 0o644); err != nil {
		return fmt.Errorf("writing memory file: %w", err)
	}

	return RebuildIndex(projectRoot)
}

// DeleteFile removes a memory file and rebuilds the index.
func DeleteFile(projectRoot, filename string) error {
	path := filepath.Join(Dir(projectRoot), filename)
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("memory file not found: %s", filename)
		}
		return fmt.Errorf("deleting memory file: %w", err)
	}
	return RebuildIndex(projectRoot)
}

// ListFiles returns all memory files (excluding the index).
func ListFiles(projectRoot string) ([]Memory, error) {
	dir := Dir(projectRoot)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading memory directory: %w", err)
	}

	var memories []Memory
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == indexFile {
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		mem, err := ReadFile(projectRoot, entry.Name())
		if err != nil {
			continue
		}
		memories = append(memories, *mem)
	}
	return memories, nil
}

// RebuildIndex regenerates MEMORY.md from all memory files.
func RebuildIndex(projectRoot string) error {
	memories, err := ListFiles(projectRoot)
	if err != nil {
		return fmt.Errorf("listing memory files for index: %w", err)
	}

	var sb strings.Builder
	sb.WriteString("# Memory Index\n\n")
	sb.WriteString(fmt.Sprintf("_Last updated: %s_\n\n", time.Now().UTC().Format(time.RFC3339)))

	if len(memories) == 0 {
		sb.WriteString("No memories stored.\n")
	} else {
		for _, mem := range memories {
			sb.WriteString(fmt.Sprintf("- [%s](%s) — %s (%s)\n", mem.Name, mem.Filename, mem.Description, mem.Type))
		}
	}

	return os.WriteFile(IndexPath(projectRoot), []byte(sb.String()), 0o644)
}

// validateFrontmatter checks that frontmatter fields are valid.
func validateFrontmatter(fm Frontmatter) error {
	if fm.Name == "" {
		return fmt.Errorf("memory name is required")
	}
	if fm.Description == "" {
		return fmt.Errorf("memory description is required")
	}
	if !validTypes[fm.Type] {
		return fmt.Errorf("invalid memory type %q: must be one of user, feedback, project, reference", fm.Type)
	}
	return nil
}

// parseFrontmatter extracts frontmatter and body from a memory file.
func parseFrontmatter(raw string) (*Frontmatter, string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, separator) {
		return nil, "", fmt.Errorf("missing frontmatter: file must start with ---")
	}

	rest := raw[len(separator):]
	endIdx := strings.Index(rest, "\n"+separator)
	if endIdx == -1 {
		return nil, "", fmt.Errorf("missing closing --- in frontmatter")
	}

	fmBlock := strings.TrimSpace(rest[:endIdx])
	body := strings.TrimSpace(rest[endIdx+len("\n"+separator):])

	fm := &Frontmatter{}
	for _, line := range strings.Split(fmBlock, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		switch key {
		case "name":
			fm.Name = val
		case "description":
			fm.Description = val
		case "type":
			fm.Type = MemoryType(val)
		}
	}

	if err := validateFrontmatter(*fm); err != nil {
		return nil, "", fmt.Errorf("invalid frontmatter: %w", err)
	}

	return fm, body, nil
}

// formatFile renders a memory file with frontmatter.
func formatFile(fm Frontmatter, content string) string {
	var sb strings.Builder
	sb.WriteString("---\n")
	sb.WriteString(fmt.Sprintf("name: %s\n", fm.Name))
	sb.WriteString(fmt.Sprintf("description: %s\n", fm.Description))
	sb.WriteString(fmt.Sprintf("type: %s\n", fm.Type))
	sb.WriteString("---\n\n")
	sb.WriteString(content)
	if !strings.HasSuffix(content, "\n") {
		sb.WriteString("\n")
	}
	return sb.String()
}

// toFilename converts a memory name to a safe filename.
func toFilename(name string) string {
	s := strings.ToLower(name)
	s = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, s)
	// Collapse multiple underscores
	for strings.Contains(s, "__") {
		s = strings.ReplaceAll(s, "__", "_")
	}
	s = strings.Trim(s, "_")
	if s == "" {
		s = "memory"
	}
	return s + ".md"
}
