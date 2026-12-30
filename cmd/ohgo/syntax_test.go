package main

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/config"
)

func TestSourceSyntaxFallbackReadsLiveSettings(t *testing.T) {
	settings := config.Default()
	if sourceSyntaxOptions(&settings).ExternalJSFallback {
		t.Fatal("fallback enabled by default")
	}
	settings.FinalSyntax = &config.FinalSyntaxSettings{ExternalJSFallback: true}
	if !sourceSyntaxOptions(&settings).ExternalJSFallback {
		t.Fatal("fallback did not follow the live settings pointer")
	}
	settings.FinalSyntax.ExternalJSFallback = false
	if sourceSyntaxOptions(&settings).ExternalJSFallback {
		t.Fatal("fallback stayed enabled after the pointer changed")
	}
}

func TestSetFinalSyntaxFallbackPersistsPreference(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	settings := config.Default()
	if err := setFinalSyntaxFallback(&settings, true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	loaded, err := config.Load("")
	if err != nil {
		t.Fatalf("load enabled: %v", err)
	}
	if loaded.FinalSyntax == nil || !loaded.FinalSyntax.ExternalJSFallback {
		t.Fatalf("loaded finalSyntax = %+v, want fallback enabled", loaded.FinalSyntax)
	}
	if err := setFinalSyntaxFallback(&settings, false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	loaded, err = config.Load("")
	if err != nil {
		t.Fatalf("load disabled: %v", err)
	}
	if loaded.FinalSyntax != nil {
		t.Fatalf("loaded finalSyntax = %+v, want removed when disabled", loaded.FinalSyntax)
	}
}
