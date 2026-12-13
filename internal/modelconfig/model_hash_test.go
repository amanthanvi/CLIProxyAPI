package modelconfig

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

func TestAPIKeyModelHashesTrackTokenLimits(t *testing.T) {
	for _, test := range []struct {
		name string
		hash func(int, config.ModelTokenLimits) string
	}{
		{"Responses", func(context int, limits config.ModelTokenLimits) string {
			return ComputeCodexModelsHash([]config.CodexModel{{Name: "model", MaxContextLength: context, ModelTokenLimits: limits}})
		}},
		{"Messages", func(context int, limits config.ModelTokenLimits) string {
			return ComputeClaudeModelsHash([]config.ClaudeModel{{Name: "model", MaxContextLength: context, ModelTokenLimits: limits}})
		}},
		{"Chat", func(context int, limits config.ModelTokenLimits) string {
			return ComputeOpenAICompatModelsHash([]config.OpenAICompatibilityModel{{Name: "model", MaxContextLength: context, ModelTokenLimits: limits}})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			empty := config.ModelTokenLimits{}
			baseline := test.hash(0, empty)
			unique := map[string]bool{baseline: true}
			for _, updated := range []string{
				test.hash(500000, empty),
				test.hash(0, config.ModelTokenLimits{MaxInputTokens: 500000}),
				test.hash(0, config.ModelTokenLimits{MaxOutputTokens: 500000}),
			} {
				if unique[updated] {
					t.Fatal("limits-only edit did not produce a distinct model hash")
				}
				unique[updated] = true
			}
			if test.hash(-1, config.ModelTokenLimits{MaxInputTokens: -1, MaxOutputTokens: -1}) != baseline {
				t.Fatal("nonpositive limits changed the model hash")
			}
		})
	}
}
