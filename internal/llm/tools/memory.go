package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/opencode-ai/opencode/internal/config"
	"github.com/opencode-ai/opencode/internal/memory"
)

// memory_read tool

const (
	MemoryReadToolName = "memory_read"
	memoryReadDesc     = `Read from the project's persistent memory system.

WHEN TO USE THIS TOOL:
- To check what memories exist (read the index)
- To read a specific memory file for context
- To recall previous decisions, feedback, or project notes

HOW TO USE:
- Call with no filename to read the MEMORY.md index (lists all memories)
- Call with a filename to read that specific memory file

TIPS:
- Start by reading the index to see what memories are available
- Memory files contain frontmatter (name, description, type) and content`
)

type MemoryReadParams struct {
	Filename string `json:"filename"`
}

type memoryReadTool struct{}

func NewMemoryReadTool() BaseTool {
	return &memoryReadTool{}
}

func (t *memoryReadTool) Info() ToolInfo {
	return ToolInfo{
		Name:        MemoryReadToolName,
		Description: memoryReadDesc,
		Parameters: map[string]any{
			"filename": map[string]any{
				"type":        "string",
				"description": "The memory filename to read. Omit to read the MEMORY.md index.",
			},
		},
		Required: []string{},
	}
}

func (t *memoryReadTool) Run(ctx context.Context, call ToolCall) (ToolResponse, error) {
	var params MemoryReadParams
	if err := json.Unmarshal([]byte(call.Input), &params); err != nil {
		return NewTextErrorResponse(fmt.Sprintf("error parsing parameters: %s", err)), nil
	}

	projectRoot := config.WorkingDirectory()

	if params.Filename == "" {
		content, err := memory.ReadIndex(projectRoot)
		if err != nil {
			return NewTextErrorResponse(fmt.Sprintf("error reading memory index: %s", err)), nil
		}
		if content == "" {
			return NewTextResponse("No memory index found. Use memory_write to create memories."), nil
		}
		return NewTextResponse(content), nil
	}

	mem, err := memory.ReadFile(projectRoot, params.Filename)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("error reading memory file: %s", err)), nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Name: %s\n", mem.Name))
	sb.WriteString(fmt.Sprintf("Description: %s\n", mem.Description))
	sb.WriteString(fmt.Sprintf("Type: %s\n", mem.Type))
	sb.WriteString(fmt.Sprintf("File: %s\n\n", mem.Filename))
	sb.WriteString(mem.Content)
	return NewTextResponse(sb.String()), nil
}

// memory_write tool

const (
	MemoryWriteToolName = "memory_write"
	memoryWriteDesc     = `Write to the project's persistent memory system. Creates or updates a memory file.

WHEN TO USE THIS TOOL:
- To save important context that should persist across sessions
- To record user preferences, project decisions, or feedback
- To store reference information for future sessions

HOW TO USE:
- Provide a name, description, type, and content
- The type must be one of: user, feedback, project, reference
- The file will be created with proper frontmatter and the index will update automatically

MEMORY TYPES:
- user: User preferences, role information, personal context
- feedback: Corrections, style preferences, workflow notes from the user
- project: Architecture decisions, tech stack, project-specific notes
- reference: Useful information, documentation links, code patterns

TIPS:
- Keep memories focused — one topic per file
- Use descriptive names — they become the filename
- Update existing memories rather than creating duplicates`
)

type MemoryWriteParams struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Content     string `json:"content"`
}

type memoryWriteTool struct{}

func NewMemoryWriteTool() BaseTool {
	return &memoryWriteTool{}
}

func (t *memoryWriteTool) Info() ToolInfo {
	return ToolInfo{
		Name:        MemoryWriteToolName,
		Description: memoryWriteDesc,
		Parameters: map[string]any{
			"name": map[string]any{
				"type":        "string",
				"description": "The name of the memory",
			},
			"description": map[string]any{
				"type":        "string",
				"description": "A one-line description of what this memory contains",
			},
			"type": map[string]any{
				"type":        "string",
				"description": "Memory type: user, feedback, project, or reference",
				"enum":        []string{"user", "feedback", "project", "reference"},
			},
			"content": map[string]any{
				"type":        "string",
				"description": "The memory content to store",
			},
		},
		Required: []string{"name", "description", "type", "content"},
	}
}

func (t *memoryWriteTool) Run(ctx context.Context, call ToolCall) (ToolResponse, error) {
	var params MemoryWriteParams
	if err := json.Unmarshal([]byte(call.Input), &params); err != nil {
		return NewTextErrorResponse(fmt.Sprintf("error parsing parameters: %s", err)), nil
	}

	if params.Name == "" {
		return NewTextErrorResponse("name is required"), nil
	}
	if params.Description == "" {
		return NewTextErrorResponse("description is required"), nil
	}
	if params.Type == "" {
		return NewTextErrorResponse("type is required"), nil
	}
	if params.Content == "" {
		return NewTextErrorResponse("content is required"), nil
	}

	projectRoot := config.WorkingDirectory()
	fm := memory.Frontmatter{
		Name:        params.Name,
		Description: params.Description,
		Type:        memory.MemoryType(params.Type),
	}

	if err := memory.WriteFile(projectRoot, fm, params.Content); err != nil {
		return NewTextErrorResponse(fmt.Sprintf("error writing memory: %s", err)), nil
	}

	return NewTextResponse(fmt.Sprintf("Memory saved: %s", params.Name)), nil
}
