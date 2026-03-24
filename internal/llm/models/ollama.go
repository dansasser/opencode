package models

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/opencode-ai/opencode/internal/logging"
	"github.com/spf13/viper"
)

const (
	ollamaDefaultEndpoint = "http://localhost:11434"
	ollamaTagsPath        = "/api/tags"
	ollamaShowPath        = "/api/show"
)

// ollamaTagsResponse is the response from GET /api/tags.
type ollamaTagsResponse struct {
	Models []ollamaModelEntry `json:"models"`
}

type ollamaModelEntry struct {
	Name       string              `json:"name"`
	Model      string              `json:"model"`
	ModifiedAt string              `json:"modified_at"`
	Size       int64               `json:"size"`
	Details    ollamaModelDetails  `json:"details"`
}

type ollamaModelDetails struct {
	Family            string `json:"family"`
	ParameterSize     string `json:"parameter_size"`
	QuantizationLevel string `json:"quantization_level"`
}

// ollamaShowRequest is the request body for POST /api/show.
type ollamaShowRequest struct {
	Name string `json:"name"`
}

// ollamaShowResponse is the response from POST /api/show.
type ollamaShowResponse struct {
	Template   string              `json:"template"`
	Parameters string              `json:"parameters"`
	Details    ollamaModelDetails  `json:"details"`
	ModelInfo  map[string]any      `json:"model_info"`
}

// OllamaEndpoint returns the configured or default Ollama endpoint.
func OllamaEndpoint() string {
	if ep := viper.GetString("providers.ollama.endpoint"); ep != "" {
		return ep
	}
	return ollamaDefaultEndpoint
}

func init() {
	endpoint := OllamaEndpoint()

	client := &http.Client{Timeout: 3 * time.Second}
	models, err := listOllamaModels(client, endpoint)
	if err != nil {
		logging.Debug("Ollama not available", "error", err, "endpoint", endpoint)
		return
	}

	if len(models) == 0 {
		logging.Debug("No Ollama models found", "endpoint", endpoint)
		return
	}

	loadOllamaModels(client, endpoint, models)

	// Ollama doesn't need a real API key but the config validator expects one
	viper.SetDefault("providers.ollama.apiKey", "ollama-local")
	viper.SetDefault("providers.ollama.endpoint", endpoint)
}

func listOllamaModels(client *http.Client, endpoint string) ([]ollamaModelEntry, error) {
	resp, err := client.Get(endpoint + ollamaTagsPath)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to Ollama: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Ollama returned status %d", resp.StatusCode)
	}

	var tags ollamaTagsResponse
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return nil, fmt.Errorf("failed to decode Ollama tags: %w", err)
	}

	return tags.Models, nil
}

func showOllamaModel(client *http.Client, endpoint, name string) (*ollamaShowResponse, error) {
	body, err := json.Marshal(ollamaShowRequest{Name: name})
	if err != nil {
		return nil, err
	}

	resp, err := client.Post(endpoint+ollamaShowPath, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to show model %s: %w", name, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Ollama show returned status %d for %s", resp.StatusCode, name)
	}

	var show ollamaShowResponse
	if err := json.NewDecoder(resp.Body).Decode(&show); err != nil {
		return nil, fmt.Errorf("failed to decode Ollama show for %s: %w", name, err)
	}

	return &show, nil
}

func loadOllamaModels(client *http.Client, endpoint string, entries []ollamaModelEntry) {
	var firstModelID ModelID
	defaultModel := viper.GetString("providers.ollama.defaultModel")

	for _, entry := range entries {
		show, err := showOllamaModel(client, endpoint, entry.Name)
		if err != nil {
			logging.Debug("Failed to get Ollama model details",
				"model", entry.Name,
				"error", err,
			)
			show = nil
		}

		model := convertOllamaModel(entry, show)
		SupportedModels[model.ID] = model

		if firstModelID == "" {
			firstModelID = model.ID
		}

		// If this is the configured default model, use it for all agents
		if defaultModel != "" && (entry.Name == defaultModel || entry.Model == defaultModel) {
			firstModelID = model.ID
		}
	}

	if firstModelID != "" {
		viper.SetDefault("agents.coder.model", firstModelID)
		viper.SetDefault("agents.summarizer.model", firstModelID)
		viper.SetDefault("agents.task.model", firstModelID)
		viper.SetDefault("agents.title.model", firstModelID)
	}
}

func convertOllamaModel(entry ollamaModelEntry, show *ollamaShowResponse) Model {
	contextWindow := int64(4096)
	supportsTools := false
	canReason := false

	if show != nil {
		contextWindow = parseContextWindow(show)
		supportsTools = detectToolCalling(show)
		canReason = detectReasoning(entry, show)
	}

	return Model{
		ID:                  ModelID("ollama." + entry.Name),
		Name:                friendlyModelName(entry.Name),
		Provider:            ProviderOllama,
		APIModel:            entry.Name,
		ContextWindow:       contextWindow,
		DefaultMaxTokens:    contextWindow / 2,
		CanReason:           canReason,
		SupportsToolCalling: supportsTools,
		SupportsAttachments: false,
	}
}

// parseContextWindow extracts the context window size from model_info.
func parseContextWindow(show *ollamaShowResponse) int64 {
	if show.ModelInfo == nil {
		return 4096
	}

	// Ollama model_info keys vary by architecture, but context length
	// is typically stored under a key ending in ".context_length"
	for key, val := range show.ModelInfo {
		if strings.HasSuffix(key, ".context_length") {
			switch v := val.(type) {
			case float64:
				if v > 0 {
					return int64(v)
				}
			case json.Number:
				if n, err := v.Int64(); err == nil && n > 0 {
					return n
				}
			}
		}
	}

	return 4096
}

// detectToolCalling checks whether the model's template includes tool calling tokens.
func detectToolCalling(show *ollamaShowResponse) bool {
	tmpl := strings.ToLower(show.Template)

	toolIndicators := []string{
		"<tool_call>",
		"<|tool_call|>",
		"<|plugin|>",
		".tools",
		"{{- range .tools }}",
		"\"type\": \"function\"",
		"<tools>",
		"[available_tools]",
	}

	for _, indicator := range toolIndicators {
		if strings.Contains(tmpl, indicator) {
			return true
		}
	}

	return false
}

// detectReasoning checks whether the model supports extended thinking/reasoning.
func detectReasoning(entry ollamaModelEntry, show *ollamaShowResponse) bool {
	name := strings.ToLower(entry.Name)

	reasoningModels := []string{
		"qwq",
		"deepseek-r1",
		"qwen3",
	}

	for _, prefix := range reasoningModels {
		if strings.Contains(name, prefix) {
			return true
		}
	}

	// Check template for thinking tokens
	tmpl := strings.ToLower(show.Template)
	thinkIndicators := []string{
		"<think>",
		"<|thinking|>",
	}
	for _, indicator := range thinkIndicators {
		if strings.Contains(tmpl, indicator) {
			return true
		}
	}

	return false
}
