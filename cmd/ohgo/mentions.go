package main

import (
	"fmt"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/tui"
)

// resolveTurnMentions resolves the "@" references a stateless surface
// received. It applies the same parser, root containment, image validation,
// and model-modality gate as the full-screen turn, so a headless run cannot
// silently treat an image reference as text.
//
// warn must be non-nil. A warning is user-facing evidence that a reference was
// not attached; suppressing it would recreate the false observation this path
// exists to prevent.
func resolveTurnMentions(root, text string, model ai.Model, warn func(string)) (agent.UserMessage, string) {
	contextText, attachments, warnings := tui.ResolveMentions(text, mentionReader(root), mentionImageReader(root))
	for _, warning := range warnings {
		warn(warning)
	}
	var images []ai.ImageContent
	for _, attachment := range attachments {
		images = append(images, attachment.Content)
	}
	if len(images) > 0 && !model.SupportsImages() {
		for _, attachment := range attachments {
			warn(fmt.Sprintf("could not attach @%s: model %s does not accept image input",
				attachment.Path, ai.Ref(model.Provider, model.ID)))
		}
		images = nil
	}
	return agent.UserMessage{Text: text, Images: images}, contextText
}
