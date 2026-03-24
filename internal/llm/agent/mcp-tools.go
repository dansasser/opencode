package agent

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/opencode-ai/opencode/internal/config"
	"github.com/opencode-ai/opencode/internal/llm/tools"
	"github.com/opencode-ai/opencode/internal/logging"
	"github.com/opencode-ai/opencode/internal/permission"
)

type mcpTool struct {
	mcpName     string
	tool        mcp.Tool
	pool        *MCPClientPool
	permissions permission.Service
}

func (b *mcpTool) Info() tools.ToolInfo {
	required := b.tool.InputSchema.Required
	if required == nil {
		required = make([]string, 0)
	}
	return tools.ToolInfo{
		Name:        fmt.Sprintf("%s_%s", b.mcpName, b.tool.Name),
		Description: b.tool.Description,
		Parameters:  b.tool.InputSchema.Properties,
		Required:    required,
	}
}

func (b *mcpTool) Run(ctx context.Context, params tools.ToolCall) (tools.ToolResponse, error) {
	sessionID, messageID := tools.GetContextValues(ctx)
	if sessionID == "" || messageID == "" {
		return tools.ToolResponse{}, fmt.Errorf("session ID and message ID are required")
	}

	permissionDescription := fmt.Sprintf("execute %s with the following parameters: %s", b.Info().Name, params.Input)
	p := b.permissions.Request(
		permission.CreatePermissionRequest{
			SessionID:   sessionID,
			Path:        config.WorkingDirectory(),
			ToolName:    b.Info().Name,
			Action:      "execute",
			Description: permissionDescription,
			Params:      params.Input,
		},
	)
	if !p {
		return tools.NewTextErrorResponse("permission denied"), nil
	}

	pc, err := b.pool.Get(b.mcpName)
	if err != nil {
		return tools.NewTextErrorResponse(fmt.Sprintf("MCP server unavailable: %s", err)), nil
	}

	toolRequest := mcp.CallToolRequest{}
	toolRequest.Params.Name = b.tool.Name
	var args map[string]any
	if err = json.Unmarshal([]byte(params.Input), &args); err != nil {
		return tools.NewTextErrorResponse(fmt.Sprintf("error parsing parameters: %s", err)), nil
	}
	toolRequest.Params.Arguments = args

	result, err := pc.CallTool(ctx, toolRequest)
	if err != nil {
		return tools.NewTextErrorResponse(err.Error()), nil
	}

	output := ""
	for _, v := range result.Content {
		if v, ok := v.(mcp.TextContent); ok {
			output = v.Text
		} else {
			output = fmt.Sprintf("%v", v)
		}
	}

	return tools.NewTextResponse(output), nil
}

func newMcpTool(name string, tool mcp.Tool, pool *MCPClientPool, permissions permission.Service) tools.BaseTool {
	return &mcpTool{
		mcpName:     name,
		tool:        tool,
		pool:        pool,
		permissions: permissions,
	}
}

// GetMcpToolsFromPool queries each connected server in the pool for its tools
// and returns them wrapped as BaseTool instances.
func GetMcpToolsFromPool(ctx context.Context, pool *MCPClientPool, permissions permission.Service) []tools.BaseTool {
	if pool == nil {
		return nil
	}

	var result []tools.BaseTool

	pool.mu.RLock()
	defer pool.mu.RUnlock()

	for name, pc := range pool.clients {
		toolsResult, err := pc.ListTools(ctx)
		if err != nil {
			logging.Error("error listing tools from MCP server", "name", name, "error", err)
			continue
		}
		for _, t := range toolsResult.Tools {
			result = append(result, newMcpTool(name, t, pool, permissions))
		}
	}

	return result
}
