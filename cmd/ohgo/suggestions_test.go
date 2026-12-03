package main

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/config"
)

// Local optimization is a transport fact, not a model-id rule: a loopback
// endpoint counts as local, a remote one does not, and a bundled provider's
// base URL is read from the catalog.
func TestLocalModelReadsTransportFacts(t *testing.T) {
	settings := config.Default()
	settings.Endpoints = map[string]config.Endpoint{
		"lmstudio": {BaseURL: "http://127.0.0.1:1234/v1"},
		"gateway":  {BaseURL: "https://models.example.com/v1"},
	}
	cases := []struct {
		ref  string
		want bool
	}{
		{ref: "lmstudio/qwen3-coder", want: true},
		{ref: "gateway/qwen3-coder", want: false},
		{ref: "ollama/qwen3-coder", want: true},
		{ref: "anthropic/claude-sonnet-4-5", want: false},
		{ref: "malformed", want: false},
	}
	for _, tc := range cases {
		if got := localModel(settings, tc.ref); got != tc.want {
			t.Errorf("localModel(%q) = %v, want %v", tc.ref, got, tc.want)
		}
	}
}
