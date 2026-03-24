package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tempRoot(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func TestWriteAndReadFile(t *testing.T) {
	root := tempRoot(t)
	fm := Frontmatter{
		Name:        "test memory",
		Description: "a test memory entry",
		Type:        TypeProject,
	}
	content := "This is the memory content."

	if err := WriteFile(root, fm, content); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	mem, err := ReadFile(root, "test_memory.md")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	if mem.Name != fm.Name {
		t.Errorf("name = %q, want %q", mem.Name, fm.Name)
	}
	if mem.Description != fm.Description {
		t.Errorf("description = %q, want %q", mem.Description, fm.Description)
	}
	if mem.Type != fm.Type {
		t.Errorf("type = %q, want %q", mem.Type, fm.Type)
	}
	if strings.TrimSpace(mem.Content) != content {
		t.Errorf("content = %q, want %q", mem.Content, content)
	}
}

func TestRebuildIndex(t *testing.T) {
	root := tempRoot(t)

	fm1 := Frontmatter{Name: "alpha", Description: "first", Type: TypeUser}
	fm2 := Frontmatter{Name: "beta", Description: "second", Type: TypeFeedback}

	WriteFile(root, fm1, "content one")
	WriteFile(root, fm2, "content two")

	idx, err := ReadIndex(root)
	if err != nil {
		t.Fatalf("ReadIndex: %v", err)
	}
	if !strings.Contains(idx, "alpha") {
		t.Errorf("index missing alpha")
	}
	if !strings.Contains(idx, "beta") {
		t.Errorf("index missing beta")
	}
}

func TestListFiles(t *testing.T) {
	root := tempRoot(t)

	WriteFile(root, Frontmatter{Name: "one", Description: "d1", Type: TypeProject}, "c1")
	WriteFile(root, Frontmatter{Name: "two", Description: "d2", Type: TypeReference}, "c2")

	files, err := ListFiles(root)
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	if len(files) != 2 {
		t.Errorf("got %d files, want 2", len(files))
	}
}

func TestDeleteFile(t *testing.T) {
	root := tempRoot(t)

	WriteFile(root, Frontmatter{Name: "deleteme", Description: "temp", Type: TypeUser}, "gone")

	if err := DeleteFile(root, "deleteme.md"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}

	_, err := ReadFile(root, "deleteme.md")
	if err == nil {
		t.Error("expected error reading deleted file")
	}
}

func TestValidateFrontmatter(t *testing.T) {
	cases := []struct {
		name string
		fm   Frontmatter
		ok   bool
	}{
		{"valid", Frontmatter{Name: "n", Description: "d", Type: TypeUser}, true},
		{"no name", Frontmatter{Description: "d", Type: TypeUser}, false},
		{"no desc", Frontmatter{Name: "n", Type: TypeUser}, false},
		{"bad type", Frontmatter{Name: "n", Description: "d", Type: "invalid"}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateFrontmatter(tc.fm)
			if tc.ok && err != nil {
				t.Errorf("expected valid, got error: %v", err)
			}
			if !tc.ok && err == nil {
				t.Error("expected error, got nil")
			}
		})
	}
}

func TestToFilename(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"simple", "simple.md"},
		{"Two Words", "two_words.md"},
		{"user-role", "user_role.md"},
		{"UPPER case", "upper_case.md"},
	}

	for _, tc := range cases {
		got := toFilename(tc.input)
		if got != tc.want {
			t.Errorf("toFilename(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestParseFrontmatter(t *testing.T) {
	raw := "---\nname: test\ndescription: a test\ntype: user\n---\n\nBody content here."
	fm, body, err := parseFrontmatter(raw)
	if err != nil {
		t.Fatalf("parseFrontmatter: %v", err)
	}
	if fm.Name != "test" {
		t.Errorf("name = %q, want test", fm.Name)
	}
	if fm.Type != TypeUser {
		t.Errorf("type = %q, want user", fm.Type)
	}
	if body != "Body content here." {
		t.Errorf("body = %q", body)
	}
}

func TestReadIndexEmpty(t *testing.T) {
	root := tempRoot(t)
	content, err := ReadIndex(root)
	if err != nil {
		t.Fatalf("ReadIndex: %v", err)
	}
	if content != "" {
		t.Errorf("expected empty, got %q", content)
	}
}

func TestEnsureDir(t *testing.T) {
	root := tempRoot(t)
	if err := EnsureDir(root); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	info, err := os.Stat(filepath.Join(root, dirName))
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if !info.IsDir() {
		t.Error("expected directory")
	}
}
