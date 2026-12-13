package cliproxy

import (
	"testing"

	"github.com/MoeForge/moego/json"
	codexmodels "github.com/router-for-me/CLIProxyAPI/v8/internal/client/codex/models"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"gopkg.in/yaml.v3"
)

func TestConfiguredModelTokenLimitsReachCatalogs(t *testing.T) {
	const modelSections = `{
		"codex-api-key":[{"models":[{"name":"test-responses-limits","alias":"responses-limits","max-context-length":500000,"max-output-tokens":500000}]}],
		"claude-api-key":[{"models":[{"name":"test-messages-limits","alias":"messages-limits","max-context-length":1000000,"max-output-tokens":262144}]}],
		"openai-compatibility":[
			{"models":[{"name":"test-chat-limits","alias":"chat-limits","max-context-length":1048576,"max-output-tokens":1048576}]},
			{"models":[{"name":"test-chat-limits","alias":"chat-limits","max-context-length":1048576,"max-input-tokens":900000,"max-output-tokens":943718}]}
		]
	}`
	var updated config.Config
	if err := json.Unmarshal([]byte(modelSections), &updated); err != nil {
		t.Fatal(err)
	}
	stored, err := yaml.Marshal(updated)
	if err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	if err := yaml.Unmarshal(stored, &cfg); err != nil {
		t.Fatal(err)
	}

	reg := registry.GetGlobalRegistry()
	cases := []struct {
		client, prefix, route  string
		models                 []*ModelInfo
		context, input, output int
	}{
		{"limits-responses", "go", "go/responses-limits", buildCodexConfigModels(&cfg.CodexKey[0]), 500000, 0, 500000},
		{"limits-messages", "go", "go/messages-limits", buildClaudeConfigModels(&cfg.ClaudeKey[0]), 1000000, 0, 262144},
		{"limits-go-chat", "go", "go/chat-limits", buildOpenAICompatibilityConfigModels(&cfg.OpenAICompatibility[0]), 1048576, 0, 1048576},
		{"limits-cline-chat", "clinepass", "clinepass/chat-limits", buildOpenAICompatibilityConfigModels(&cfg.OpenAICompatibility[1]), 1048576, 900000, 943718},
	}
	for _, test := range cases {
		for _, model := range test.models {
			if model.InputTokenLimit != 0 || model.OutputTokenLimit != 0 || model.MaxCompletionTokens != 0 {
				t.Errorf("discovery limits changed execution defaults for %s", test.route)
			}
		}
		reg.RegisterClient(test.client, test.prefix, applyModelPrefixes(test.models, test.prefix, true))
		t.Cleanup(func() { reg.UnregisterClient(test.client) })
	}
	codex := codexmodels.BuildResponseForLocalRegistry(reg.GetAvailableModels("openai"), reg, nil, nil, false, false, false, "pi")
	catalogs := []struct {
		label, id, input, output string
		rows                     []map[string]any
	}{
		{"Codex", "slug", "max_input_tokens", "max_tokens", codex["models"].([]map[string]any)},
		{"Messages", "id", "max_input_tokens", "max_tokens", reg.GetAvailableModels("claude")},
		{"Gemini", "name", "inputTokenLimit", "outputTokenLimit", reg.GetAvailableModels("gemini")},
	}
	for _, catalog := range catalogs {
		for _, test := range cases {
			var row map[string]any
			for _, candidate := range catalog.rows {
				if candidate[catalog.id] == test.route {
					row = candidate
					break
				}
			}
			if row == nil {
				t.Errorf("%s catalog missed %s", catalog.label, test.route)
				continue
			}
			if row[catalog.output] != test.output {
				t.Errorf("%s %s output = %v, want %d", catalog.label, test.route, row[catalog.output], test.output)
			}
			var wantInput any = test.input
			if test.input == 0 {
				wantInput = test.context
				if catalog.label == "Codex" {
					wantInput = nil
				}
			}
			if row[catalog.input] != wantInput {
				t.Errorf("%s %s input = %v, want %v", catalog.label, test.route, row[catalog.input], wantInput)
			}
			if catalog.label == "Codex" && (row["context_window"] != test.context || row["max_context_window"] != test.context) {
				t.Errorf("%s context = %v/%v, want %d", test.route, row["context_window"], row["max_context_window"], test.context)
			}
		}
	}
}
