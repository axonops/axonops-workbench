package aisettings

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/axonops/axonops-workbench/internal/services/crypto"
)

const maxModels = 500

// Models is the list a provider offers, for the model field to choose from.
// When the provider cannot be asked, Models is empty and Reason and Message
// say why, as in a Check; the page then lets the user type a model.
type Models struct {
	Models  []string `json:"models"`
	Reason  string   `json:"reason"`
	Message string   `json:"message,omitempty"`
}

// ModelsRequest names the provider and, optionally, a base URL the user has
// typed but not saved yet. The key is always the stored one.
type ModelsRequest struct {
	Provider string `json:"provider"`
	URL      string `json:"url"`
}

// Not models one chats with; OpenAI lists them among the others.
var notChat = []string{"embedding", "tts", "whisper", "dall-e", "moderation", "transcribe", "audio", "realtime", "image", "search", "davinci", "babbage"}

// Models asks the provider for the models it offers, with the stored key.
func (m *Manager) Models(ctx context.Context, r ModelsRequest) (Models, error) {
	p, ok := lookup(r.Provider)
	if !ok || !validURL(strings.TrimSpace(r.URL)) {
		return Models{}, ErrInvalidInput
	}
	a := Active{Provider: p.ID, URL: strings.TrimSpace(r.URL)}
	if a.URL == "" {
		saved, err := m.get(ctx, urlKey(p.ID))
		if err != nil {
			return Models{}, err
		}
		a.URL = saved
	}
	if a.URL == "" {
		a.URL = p.DefaultURL
	}
	if p.NeedsKey {
		k, err := m.APIKey(ctx, p.ID)
		if errors.Is(err, crypto.ErrKeyNotFound) {
			return Models{Models: []string{}, Reason: ReasonNotConfigured}, nil
		}
		if err != nil {
			return Models{}, err
		}
		a.APIKey = k
	}
	return m.listModels(ctx, a), nil
}

func (m *Manager) listModels(ctx context.Context, a Active) Models {
	out := Models{Models: []string{}}
	if m.prober == nil {
		out.Reason, out.Message = unavailableFailure.Reason, unavailableFailure.Message
		return out
	}
	models, f := m.prober.Models(ctx, a)
	if f != nil {
		out.Reason, out.Message = f.Reason, f.Message
		return out
	}
	for _, id := range models {
		if !validModel(id) || slices.Contains(out.Models, id) || (a.Provider == "openai" && isNotChat(id)) {
			continue
		}
		out.Models = append(out.Models, id)
		if len(out.Models) == maxModels {
			break
		}
	}
	slices.Sort(out.Models)
	out.Reason = ReasonOK
	return out
}

func isNotChat(id string) bool {
	lower := strings.ToLower(id)
	for _, w := range notChat {
		if strings.Contains(lower, w) {
			return true
		}
	}
	return false
}
