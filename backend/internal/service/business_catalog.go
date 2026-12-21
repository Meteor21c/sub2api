package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

var (
	ErrCatalogChanged     = errors.New("catalog or account changed")
	ErrCatalogUnavailable = errors.New("catalog unavailable")
	// Only recognizable text model families may be added automatically by the owner action.
	catalogAddable = regexp.MustCompile(`(?i)^(?:gpt-[0-9]|o[1-9]|codex-|claude-|grok-|deepseek-|glm-|kimi-|mimo-|step-|qwen|minimax-m|gemini-[0-9]|chatgpt-|llama-|mistral-|doubao-[0-9])[-a-z0-9_.:\[\]]*$`)
)

type CatalogChange struct {
	At      string   `json:"at"`
	Synced  bool     `json:"synced,omitempty"`
	Added   []string `json:"added,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// No credentials, upstream URLs, raw errors or unfiltered account data in this projection.
type BusinessCatalogAccount struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Platform  string          `json:"platform"`
	Status    string          `json:"status"`
	Count     int             `json:"count"`
	CheckedAt string          `json:"checked_at"`
	NextAt    string          `json:"next_at"`
	SyncedAt  string          `json:"synced_at,omitempty"`
	Changes   []CatalogChange `json:"changes,omitempty"`
	Added     []string        `json:"added,omitempty"`
	Removed   []string        `json:"removed,omitempty"`
	Protected []string        `json:"protected,omitempty"`
	Paused    []string        `json:"paused,omitempty"`
}

type CatalogSyncRequest struct {
	CheckedAt string   `json:"checked_at" binding:"required"`
	Added     []string `json:"added" binding:"max=256,dive,max=160"`
	Removed   []string `json:"removed" binding:"max=256,dive,max=160"`
}

type businessCatalogWriter interface {
	WriteBusinessCatalog(context.Context, *Account, *CatalogProbeSnapshot, map[string]any) error
}

func catalogTextID(id string) bool {
	id = strings.ToLower(strings.TrimSpace(codexProviderQualifiedModelID(id)))
	if id == "" || isCodexDedicatedMediaModel(id) || isGeminiImageOutputModel(id) {
		return false
	}
	for _, part := range []string{"image", "imagine", "video", "banana", "seedance", "kling", "superres", "sora", "veo-", "dall-e", "midjourney", "minimax-h", "sd 933", "audio", "speech", "tts", "embedding", "whisper", "imagen", "recraft", "flux-", "seedream", "wan2."} {
		if strings.Contains(id, part) {
			return false
		}
	}
	return true
}

func catalogTextAccount(a *Account) bool {
	if a == nil || a.Type != AccountTypeAPIKey || !a.Schedulable || !a.IsActive() || a.Extra[CatalogProbeEnabledKey] != true || IsFZYVideoBridgeAccount(a) || IsHajimiVideoAccount(a) {
		return false
	}
	raw, _ := a.Credentials["model_mapping"].(map[string]any)
	for k, v := range raw {
		if id, ok := v.(string); ok && catalogTextID(id) && catalogTextID(k) {
			return true
		}
	}
	return len(raw) == 0
}

func textCatalogValues(ids []string) []string {
	var result []string
	for _, id := range ids {
		if catalogTextID(id) {
			result = append(result, id)
		}
	}
	sort.Strings(result)
	return slices.Compact(result)
}

func savedCatalog(a *Account) CatalogProbeSnapshot {
	var snap CatalogProbeSnapshot
	if raw, err := json.Marshal(a.Extra[CatalogProbeKey]); err == nil {
		if json.Unmarshal(raw, &snap) != nil {
			return CatalogProbeSnapshot{Status: "incomplete"}
		}
	}
	// Older snapshots stored the full difference, but no upstream model list.
	// Reconstruct the last valid baseline without claiming a new event.
	if snap.Status == "ok" && len(snap.Models) == 0 {
		raw, _ := a.Credentials["model_mapping"].(map[string]any)
		for k, v := range raw {
			id, _ := v.(string)
			if !strings.ContainsAny(k+id, "*?") && catalogTextID(k) && !slices.Contains(snap.Missing, id) {
				snap.Models = append(snap.Models, id)
			}
		}
		snap.Models = textCatalogValues(append(snap.Models, snap.Pending...))
		snap.Pending = textCatalogValues(snap.Pending)
		snap.Missing = textCatalogValues(snap.Missing)
		snap.Count = len(snap.Models)
		if snap.Count == 0 {
			snap.Status = "incomplete"
		}
	}
	return snap
}

func (snap *CatalogProbeSnapshot) recordChanges(ids []string, now time.Time) {
	if len(snap.Models) > 0 && !slices.Equal(snap.Models, ids) {
		change := CatalogChange{At: snap.CheckedAt}
		for _, id := range ids {
			if !slices.Contains(snap.Models, id) {
				change.Added = append(change.Added, id)
			}
		}
		for _, id := range snap.Models {
			if !slices.Contains(ids, id) {
				change.Removed = append(change.Removed, id)
			}
		}
		snap.Changes = append([]CatalogChange{change}, snap.Changes...)
	}
	snap.Models = ids
	snap.trimChanges(now)
}

func (snap *CatalogProbeSnapshot) trimChanges(now time.Time) {
	// Bound both the number of events and the total size of the JSON snapshot.
	size := 0
	for i, event := range snap.Changes {
		size += len(event.Added) + len(event.Removed)
		if i >= 12 || size > 512 || event.At < now.UTC().Add(-7*24*time.Hour).Format(time.RFC3339) {
			snap.Changes = snap.Changes[:i]
			break
		}
	}
}

func catalogRow(a *Account, s CatalogProbeSnapshot, now time.Time) BusinessCatalogAccount {
	s.trimChanges(now)
	row := BusinessCatalogAccount{ID: a.ID, Name: a.Name, Platform: a.Platform, Status: s.Status, CheckedAt: s.CheckedAt, NextAt: s.NextAt, Count: s.Count, Changes: s.Changes, SyncedAt: s.SyncedAt}
	if row.Status == "" {
		row.Status = "waiting"
	}
	if s.Until > now.UTC().Format(time.RFC3339) {
		for id, paused := range s.Paused {
			if paused && catalogTextID(id) {
				row.Paused = append(row.Paused, id)
			}
		}
		sort.Strings(row.Paused)
	}
	if s.Status != "ok" {
		return row
	}
	mapping, _ := a.Credentials["model_mapping"].(map[string]any)
	manual := len(mapping) == 0
	for k, v := range mapping {
		target, ok := v.(string)
		if !ok || strings.ContainsAny(k+target, "*?") {
			manual = true
		}
	}
	for _, id := range textCatalogValues(s.Pending) {
		_, exists := mapping[id]
		if manual || exists || !catalogAddable.MatchString(id) {
			row.Protected = append(row.Protected, id)
			continue
		}
		row.Added = append(row.Added, id)
	}
	for _, id := range textCatalogValues(s.Missing) {
		if manual || mapping[id] != id {
			row.Protected = append(row.Protected, id)
			continue
		}
		row.Removed = append(row.Removed, id)
	}
	return row
}

func (s *UpstreamBillingProbeService) BusinessCatalog(ctx context.Context) ([]BusinessCatalogAccount, error) {
	if s == nil || s.accountRepo == nil {
		return nil, ErrCatalogUnavailable
	}
	accounts, err := s.accountRepo.FindByExtraField(ctx, CatalogProbeEnabledKey, true)
	if err != nil {
		return nil, err
	}
	rows := make([]BusinessCatalogAccount, 0, len(accounts))
	now := s.now().UTC()
	for i := range accounts {
		a := &accounts[i]
		if catalogTextAccount(a) && (!a.AutoPauseOnExpired || a.ExpiresAt == nil || now.Before(*a.ExpiresAt)) {
			rows = append(rows, catalogRow(a, savedCatalog(a), now))
		}
	}
	return rows, nil
}

func (req *CatalogSyncRequest) validSelection(preview BusinessCatalogAccount) bool {
	if preview.Status != "ok" || req.CheckedAt == "" || req.CheckedAt != preview.CheckedAt || len(req.Added)+len(req.Removed) == 0 {
		return false
	}
	seen := make(map[string]bool)
	subset := func(selected, allowed []string) bool {
		for _, id := range selected {
			if seen[id] || !slices.Contains(allowed, id) {
				return false
			}
			seen[id] = true
		}
		return true
	}
	return subset(req.Added, preview.Added) && subset(req.Removed, preview.Removed)
}

// Only apply checked items from a verified preview. Recheck the whole
// actionable delta, even if the owner selected just one item.
func (s *UpstreamBillingProbeService) CheckBusinessCatalog(ctx context.Context, id int64, req *CatalogSyncRequest) (BusinessCatalogAccount, error) {
	var zero BusinessCatalogAccount
	if s == nil || s.accountRepo == nil || s.accountTestService == nil || s.accountTestService.httpUpstream == nil {
		return zero, ErrCatalogUnavailable
	}
	writer, ok := s.accountRepo.(businessCatalogWriter)
	if !ok {
		return zero, ErrCatalogUnavailable
	}
	a, err := s.accountRepo.GetByID(ctx, id)
	if err != nil || !catalogTextAccount(a) || !a.IsSchedulable() {
		return zero, ErrCatalogUnavailable
	}
	now := s.now().UTC().Truncate(time.Second)
	previous := savedCatalog(a)
	preview := catalogRow(a, previous, now)
	if req != nil && !req.validSelection(preview) {
		return zero, ErrCatalogChanged
	}
	readCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	start := time.Now()
	body := s.accountTestService.readCatalogProbe(readCtx, a)
	snap := evaluateCatalog(a, body, now)
	snap.DurationMS = time.Since(start).Milliseconds()
	if previous.NextAt > snap.CheckedAt && previous.NextAt < snap.NextAt {
		snap.NextAt = previous.NextAt
	}
	row := catalogRow(a, *snap, now)
	var next map[string]any
	if req != nil && row.Status == "ok" && slices.Equal(row.Added, preview.Added) && slices.Equal(row.Removed, preview.Removed) {
		old, _ := a.Credentials["model_mapping"].(map[string]any)
		next = maps.Clone(old)
		for _, model := range req.Added {
			next[model] = model
		}
		for _, model := range req.Removed {
			delete(next, model)
		}
		if len(next) == 0 || len(next) > catalogMaxIDs {
			return zero, ErrCatalogUnavailable
		}
		// Recompute against the accepted map, retaining the actual upstream history.
		updated := *a
		updated.Credentials = maps.Clone(a.Credentials)
		updated.Credentials["model_mapping"] = next
		applied := evaluateCatalog(&updated, body, now)
		if applied.Status != "ok" {
			return zero, ErrCatalogUnavailable
		}
		applied.DurationMS, applied.NextAt, applied.SyncedAt = snap.DurationMS, snap.NextAt, snap.CheckedAt
		applied.Changes = append([]CatalogChange{{At: snap.CheckedAt, Synced: true, Added: req.Added, Removed: req.Removed}}, applied.Changes...)
		applied.trimChanges(now)
		snap = applied
		row = catalogRow(&updated, *snap, now)
	}
	if err := writer.WriteBusinessCatalog(ctx, a, snap, next); err != nil {
		return zero, err
	}
	if req != nil && next == nil {
		return zero, ErrCatalogChanged
	}
	return row, nil
}
