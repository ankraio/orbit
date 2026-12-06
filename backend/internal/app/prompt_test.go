package app

import (
	"strings"
	"testing"
)

func TestSystemPromptNamesTheModelAndAsksForAction(t *testing.T) {
	s, _ := fixture(t)
	s.cfg.Model, s.cfg.ModelBaseURL, s.cfg.ModelKey = "qwen2.5-0.5b-instruct", "http://qwen.orbit-models.svc.cluster.local:8080/v1", "secret-model-key"
	prompt := s.systemPrompt(Agent{ID: "one", Name: "Atlas", Mission: "Help"})
	for _, want := range []string{"You run on the model qwen2.5-0.5b-instruct", "a private model server in Orbit's cluster", "orbit_browser", "Never reply only that you are ready", "/api/agents/one/file"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	for _, secret := range []string{"secret-model-key", "qwen.orbit-models"} {
		if strings.Contains(prompt, secret) {
			t.Errorf("prompt exposes %q", secret)
		}
	}
	s.cfg.Model = ""
	if prompt := s.systemPrompt(Agent{Name: "Atlas"}); !strings.Contains(prompt, "no model id configured") {
		t.Errorf("prompt without a model = %q", prompt)
	}
}

func TestModelEndpointKind(t *testing.T) {
	for baseURL, want := range map[string]string{
		"https://openrouter.ai/api/v1":                  "OpenRouter",
		"http://qwen.orbit-models.svc.cluster.local/v1": "a private model server in Orbit's cluster",
		"http://host.docker.internal:11434/v1":          "a local model server",
		"https://api.example.com/v1":                    "an OpenAI-compatible API at api.example.com",
		"":                                              "an unconfigured endpoint",
	} {
		if got := modelEndpointKind(baseURL); got != want {
			t.Errorf("modelEndpointKind(%q) = %q, want %q", baseURL, got, want)
		}
	}
}

func TestSystemPromptAsksForMultiSourceResearch(t *testing.T) {
	s := &Server{cfg: Config{Model: "google/gemini-2.5-flash", ModelBaseURL: "https://openrouter.ai/api/v1"}}
	prompt := s.systemPrompt(Agent{Name: "Atlas"})
	for _, want := range []string{"orbit_research", "several varied queries", "local language", "never say you cannot do it", "never end by offering to look further"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("system prompt lacks %q", want)
		}
	}
}
func TestSystemPromptHandsSensitiveStepsToTheUser(t *testing.T) {
	s, _ := fixture(t)
	prompt := s.systemPrompt(Agent{ID: "one", Name: "Atlas"})
	for _, want := range []string{"orbit_handoff", "Never ask for passwords", "irreversible"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("system prompt lacks %q", want)
		}
	}
}
func TestSystemPromptWorksInTheSignedInOrganisationsPlayground(t *testing.T) {
	s, _ := fixture(t)
	prompt := s.systemPrompt(Agent{ID: "one", Name: "Atlas"})
	for _, want := range []string{"any organisation", "ankra login", "Always assume the playground", "ankra cluster playground create"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("system prompt lacks %q", want)
		}
	}
}
