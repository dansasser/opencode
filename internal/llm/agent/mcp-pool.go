package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/opencode-ai/opencode/internal/config"
	"github.com/opencode-ai/opencode/internal/logging"
	"github.com/opencode-ai/opencode/internal/version"
)

// NotificationHandler is called when an MCP server sends a notification.
type NotificationHandler func(method string, params json.RawMessage)

// PersistentMCPClient wraps an mcp-go client with reconnection and notification support.
type PersistentMCPClient struct {
	name   string
	config config.MCPServer

	client client.MCPClient
	mu     sync.RWMutex

	notificationHandlers map[string][]NotificationHandler
	notificationMu       sync.RWMutex

	connected bool
	done      chan struct{}
}

// MCPClientPool manages persistent MCP client connections, one per configured server.
type MCPClientPool struct {
	clients map[string]*PersistentMCPClient
	mu      sync.RWMutex
	done    chan struct{}
}

// NewMCPClientPool creates a pool and connects to all configured MCP servers.
// Servers that fail to connect are logged and skipped — they will be retried
// in the background reconnection loop.
func NewMCPClientPool(ctx context.Context) *MCPClientPool {
	pool := &MCPClientPool{
		clients: make(map[string]*PersistentMCPClient),
		done:    make(chan struct{}),
	}

	for name, cfg := range config.Get().MCPServers {
		pc := &PersistentMCPClient{
			name:                 name,
			config:               cfg,
			notificationHandlers: make(map[string][]NotificationHandler),
			done:                 make(chan struct{}),
		}

		if err := pc.connect(ctx); err != nil {
			logging.Error("failed to connect MCP server", "name", name, "error", err)
		}

		pool.mu.Lock()
		pool.clients[name] = pc
		pool.mu.Unlock()

		go pc.reconnectLoop()
	}

	return pool
}

// Get returns the persistent client for the named server, or an error if
// the server is unknown or not currently connected.
func (p *MCPClientPool) Get(serverName string) (*PersistentMCPClient, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	pc, ok := p.clients[serverName]
	if !ok {
		return nil, fmt.Errorf("unknown MCP server: %s", serverName)
	}

	pc.mu.RLock()
	connected := pc.connected
	pc.mu.RUnlock()

	if !connected {
		return nil, fmt.Errorf("MCP server %s is not connected", serverName)
	}

	return pc, nil
}

// IsConnected returns true if the named server has an active connection.
func (p *MCPClientPool) IsConnected(serverName string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()

	pc, ok := p.clients[serverName]
	if !ok {
		return false
	}

	pc.mu.RLock()
	defer pc.mu.RUnlock()
	return pc.connected
}

// OnNotification registers a notification handler on every client in the pool
// for the given method. This is useful for subscribing to cross-cutting
// notifications (e.g. channel messages) regardless of which MCP server sends them.
func (p *MCPClientPool) OnNotification(method string, handler NotificationHandler) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	for _, pc := range p.clients {
		pc.OnNotification(method, handler)
	}
}

// Close shuts down all persistent clients and stops reconnection loops.
func (p *MCPClientPool) Close() {
	close(p.done)

	p.mu.RLock()
	defer p.mu.RUnlock()

	for name, pc := range p.clients {
		close(pc.done)
		pc.mu.Lock()
		if pc.client != nil {
			if err := pc.client.Close(); err != nil {
				logging.Error("error closing MCP client", "name", name, "error", err)
			}
			pc.connected = false
		}
		pc.mu.Unlock()
	}
}

// connect creates and initializes the underlying mcp-go client.
func (pc *PersistentMCPClient) connect(ctx context.Context) error {
	pc.mu.Lock()
	defer pc.mu.Unlock()

	if pc.connected && pc.client != nil {
		return nil
	}

	var c client.MCPClient
	var err error

	switch pc.config.Type {
	case config.MCPStdio:
		c, err = client.NewStdioMCPClient(
			pc.config.Command,
			pc.config.Env,
			pc.config.Args...,
		)
	case config.MCPSse:
		var sseClient *client.SSEMCPClient
		sseClient, err = client.NewSSEMCPClient(
			pc.config.URL,
			client.WithHeaders(pc.config.Headers),
		)
		if err == nil {
			if startErr := sseClient.Start(ctx); startErr != nil {
				return fmt.Errorf("SSE start failed: %w", startErr)
			}
			c = sseClient
		}
	default:
		return fmt.Errorf("unsupported MCP type: %s", pc.config.Type)
	}

	if err != nil {
		return fmt.Errorf("create client: %w", err)
	}

	// Register notification forwarding before Initialize so we don't miss anything.
	c.OnNotification(func(n mcp.JSONRPCNotification) {
		pc.dispatchNotification(n)
	})

	initReq := mcp.InitializeRequest{}
	initReq.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initReq.Params.ClientInfo = mcp.Implementation{
		Name:    "OpenCode",
		Version: version.Version,
	}

	if _, err := c.Initialize(ctx, initReq); err != nil {
		_ = c.Close()
		return fmt.Errorf("initialize: %w", err)
	}

	pc.client = c
	pc.connected = true
	logging.Info("MCP server connected", "name", pc.name)
	return nil
}

// reconnectLoop runs until the done channel is closed. If the client is
// disconnected it will attempt to reconnect with exponential backoff.
func (pc *PersistentMCPClient) reconnectLoop() {
	backoff := 2 * time.Second
	maxBackoff := 60 * time.Second

	for {
		select {
		case <-pc.done:
			return
		case <-time.After(backoff):
		}

		pc.mu.RLock()
		connected := pc.connected
		pc.mu.RUnlock()

		if connected {
			// Ping to verify the connection is alive.
			pc.mu.RLock()
			c := pc.client
			pc.mu.RUnlock()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := c.Ping(ctx)
			cancel()

			if err == nil {
				backoff = 2 * time.Second
				continue
			}

			logging.Warn("MCP server ping failed, marking disconnected", "name", pc.name, "error", err)
			pc.mu.Lock()
			pc.connected = false
			if pc.client != nil {
				_ = pc.client.Close()
				pc.client = nil
			}
			pc.mu.Unlock()
		}

		// Attempt reconnection.
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := pc.connect(ctx)
		cancel()

		if err != nil {
			logging.Warn("MCP reconnect failed", "name", pc.name, "error", err, "retry_in", backoff)
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		backoff = 2 * time.Second
	}
}

// dispatchNotification routes incoming notifications to registered handlers.
func (pc *PersistentMCPClient) dispatchNotification(n mcp.JSONRPCNotification) {
	method := n.Method

	raw, err := json.Marshal(n.Params)
	if err != nil {
		logging.Error("failed to marshal notification params", "method", method, "error", err)
		return
	}

	pc.notificationMu.RLock()
	handlers := pc.notificationHandlers[method]
	pc.notificationMu.RUnlock()

	for _, h := range handlers {
		h(method, raw)
	}
}

// OnNotification registers a handler for the given notification method.
// Multiple handlers can be registered per method.
func (pc *PersistentMCPClient) OnNotification(method string, handler NotificationHandler) {
	pc.notificationMu.Lock()
	defer pc.notificationMu.Unlock()
	pc.notificationHandlers[method] = append(pc.notificationHandlers[method], handler)
}

// CallTool calls a tool on the underlying MCP client.
func (pc *PersistentMCPClient) CallTool(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	pc.mu.RLock()
	c := pc.client
	connected := pc.connected
	pc.mu.RUnlock()

	if !connected || c == nil {
		return nil, fmt.Errorf("MCP server %s is not connected", pc.name)
	}

	return c.CallTool(ctx, request)
}

// ListTools returns the tools exposed by the underlying MCP server.
func (pc *PersistentMCPClient) ListTools(ctx context.Context) (*mcp.ListToolsResult, error) {
	pc.mu.RLock()
	c := pc.client
	connected := pc.connected
	pc.mu.RUnlock()

	if !connected || c == nil {
		return nil, fmt.Errorf("MCP server %s is not connected", pc.name)
	}

	return c.ListTools(ctx, mcp.ListToolsRequest{})
}

// Name returns the server name this client is associated with.
func (pc *PersistentMCPClient) Name() string {
	return pc.name
}
