package service

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
)

const (
	// GrokSupportedModelsSourceUpstream means the text models come from the
	// account's fresh upstream /models observation.
	GrokSupportedModelsSourceUpstream = "upstream"
	// GrokSupportedModelsSourceBuiltin means no fresh same-scope observation
	// exists and the built-in xAI catalog was used.
	GrokSupportedModelsSourceBuiltin = "builtin"
)

// GrokSupportedModels is the model list behind the admin "fill latest
// supported models" action. It only lists canonical model IDs; client-side
// compatibility aliases (grok-latest, *-latest, composer-2.5, ...) belong in
// model mappings, not in the supported-model catalog.
type GrokSupportedModels struct {
	Models    []string `json:"models"`
	Source    string   `json:"source"`
	FetchedAt string   `json:"fetched_at,omitempty"`
	ExpiresAt string   `json:"expires_at,omitempty"`
}

// GetGrokSupportedModels returns the account's fresh upstream catalog when one
// was observed for the current models endpoint within the TTL, otherwise the
// built-in catalog. It never sends HTTP or writes the account. A nil or
// non-Grok account yields the built-in catalog.
func (s *AccountTestService) GetGrokSupportedModels(ctx context.Context, account *Account) *GrokSupportedModels {
	if s == nil || account == nil || !account.IsGrok() || account.ID <= 0 {
		return BuiltinGrokSupportedModels()
	}
	return ResolveGrokSupportedModels(s.grokModelDiagnosticsScope(ctx, account), parseGrokObservedModels(account.Extra), time.Now().UTC())
}

// BuiltinGrokSupportedModels returns the built-in xAI catalog.
func BuiltinGrokSupportedModels() *GrokSupportedModels {
	return &GrokSupportedModels{
		Models: orderGrokSupportedModels(xai.DefaultModelIDs()),
		Source: GrokSupportedModelsSourceBuiltin,
	}
}

// ResolveGrokSupportedModels picks the catalog for one account. Only a fresh
// observation whose scope matches the current models endpoint is trusted, the
// same rule the model diagnostics use before claiming a model is not listed.
// The upstream /models endpoint only covers text models, so built-in Imagine
// media models are kept alongside the observed text catalog.
func ResolveGrokSupportedModels(current *GrokCatalogScope, snapshot *GrokObservedModelsSnapshot, now time.Time) *GrokSupportedModels {
	state, fetched, haveFetched := grokModelDiagnosticState(current, snapshot, now)
	if state != grokModelDiagnosticStateFresh || snapshot == nil || !haveFetched {
		return BuiltinGrokSupportedModels()
	}
	models := make([]string, 0, len(snapshot.Models)+8)
	for _, model := range snapshot.Models {
		if trimmed := strings.TrimSpace(model); trimmed != "" {
			models = append(models, trimmed)
		}
	}
	for _, model := range xai.DefaultModelIDs() {
		if xai.IsGrokImagineModel(model) {
			models = append(models, model)
		}
	}
	return &GrokSupportedModels{
		Models:    orderGrokSupportedModels(models),
		Source:    GrokSupportedModelsSourceUpstream,
		FetchedAt: fetched.UTC().Format(time.RFC3339Nano),
		ExpiresAt: fetched.UTC().Add(grokObservedModelsTTL).Format(time.RFC3339Nano),
	}
}

// orderGrokSupportedModels removes duplicates and orders text models before
// media models. Known IDs keep the built-in catalog order (newest first);
// IDs unknown to the built-in catalog follow in lexical order.
func orderGrokSupportedModels(models []string) []string {
	rank := make(map[string]int)
	for i, model := range xai.DefaultModelIDs() {
		rank[model] = i
	}
	seen := make(map[string]struct{}, len(models))
	out := make([]string, 0, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		if _, ok := seen[model]; ok {
			continue
		}
		seen[model] = struct{}{}
		out = append(out, model)
	}
	sort.SliceStable(out, func(i, j int) bool {
		mediaI, mediaJ := xai.IsGrokImagineModel(out[i]), xai.IsGrokImagineModel(out[j])
		if mediaI != mediaJ {
			return !mediaI
		}
		rankI, knownI := rank[out[i]]
		rankJ, knownJ := rank[out[j]]
		switch {
		case knownI && knownJ:
			return rankI < rankJ
		case knownI != knownJ:
			return knownI
		default:
			return out[i] < out[j]
		}
	})
	return out
}
