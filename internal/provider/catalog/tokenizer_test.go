package catalog

import (
	"encoding/json"
	"testing"
)

func TestJSONTokenizerResolvesToModel(t *testing.T) {
	const withTokenizer = `{
		"providers": {"test": {"name": "Test", "baseUrl": "https://example.test"}},
		"models": {"test": {"m": {
			"id": "m", "name": "M", "api": "openai-chat-completions", "provider": "test",
			"contextWindow": 1000, "maxTokens": 100, "reasoning": false,
			"input": ["text"], "tokenizer": "o200k_base"
		}}}
	}`
	var doc document
	if err := json.Unmarshal([]byte(withTokenizer), &doc); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	model, err := doc.Models["test"]["m"].toModel(doc.Providers["test"])
	if err != nil {
		t.Fatalf("toModel: %v", err)
	}
	if model.Tokenizer != "o200k_base" {
		t.Errorf("model.Tokenizer = %q, want the JSON encoding", model.Tokenizer)
	}

	const withoutTokenizer = `{
		"providers": {"test": {"name": "Test", "baseUrl": "https://example.test"}},
		"models": {"test": {"m": {
			"id": "m", "name": "M", "api": "openai-chat-completions", "provider": "test",
			"contextWindow": 1000, "maxTokens": 100, "reasoning": false,
			"input": ["text"]
		}}}
	}`
	var bare document
	if err := json.Unmarshal([]byte(withoutTokenizer), &bare); err != nil {
		t.Fatalf("decode catalog without tokenizer: %v", err)
	}
	bareModel, err := bare.Models["test"]["m"].toModel(bare.Providers["test"])
	if err != nil {
		t.Fatalf("toModel without tokenizer: %v", err)
	}
	if bareModel.Tokenizer != "" {
		t.Errorf("model.Tokenizer = %q, want empty when the JSON omits it", bareModel.Tokenizer)
	}
}
