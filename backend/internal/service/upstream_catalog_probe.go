package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	CatalogProbeEnabledKey = "upstream_catalog_probe_enabled"
	CatalogProbeKey        = "upstream_catalog_probe"
	catalogMaxIDs          = 256
)

// Probe state is independent of mappings, billing, manual pauses and upstream quotas.
// Failed reads neither advance the last reliable baseline nor renew a pause.
type CatalogProbeSnapshot struct {
	Models     []string        `json:"models,omitempty"`
	Changes    []CatalogChange `json:"changes,omitempty"`
	SyncedAt   string          `json:"synced_at,omitempty"`
	CheckedAt  string          `json:"checked_at"`
	NextAt     string          `json:"next_at"`
	Status     string          `json:"status"`
	DurationMS int64           `json:"duration_ms"`
	Bytes      int             `json:"bytes"`
	Count      int             `json:"count"`
	Pending    []string        `json:"pending,omitempty"`
	Missing    []string        `json:"missing,omitempty"`
	Seen       map[string]bool `json:"seen,omitempty"`
	Paused     map[string]bool `json:"paused,omitempty"`
	Until      string          `json:"until,omitempty"`
}

type catalogProbeStore interface {
	NextCatalogProbeAccount(context.Context, time.Time) (*Account, error)
	SaveCatalogProbe(context.Context, *Account, *CatalogProbeSnapshot) error
}

// Run independently of billing refreshes. One serial GET per minute at most,
// including startup catch-up. Persist the next due time across restarts.
func (s *UpstreamBillingProbeService) runCatalogLoop() {
	defer s.wg.Done()
	store, ok := s.accountRepo.(catalogProbeStore)
	if !ok || s.accountTestService == nil || s.accountTestService.httpUpstream == nil {
		return
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if err := s.runCatalogTick(s.parentCtx, store); err != nil && s.parentCtx.Err() == nil {
			slog.Warn("model catalog probe storage or leadership unavailable")
		}
		select {
		case <-s.parentCtx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *UpstreamBillingProbeService) runCatalogTick(parent context.Context, store catalogProbeStore) error {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	release, ok, err := s.tryAcquireLeaderLock(ctx, "upstream:catalog:probe:leader")
	if err != nil || !ok {
		return err
	}
	defer release()
	now := s.now().UTC().Truncate(time.Second)
	account, err := store.NextCatalogProbeAccount(ctx, now)
	if err != nil || account == nil || account.Type != AccountTypeAPIKey || account.Status != StatusActive || !account.Schedulable || account.Extra[CatalogProbeEnabledKey] != true {
		return err
	}
	start := time.Now()
	readCtx, done := context.WithTimeout(ctx, 8*time.Second)
	body := s.accountTestService.readCatalogProbe(readCtx, account)
	done()
	snapshot := evaluateCatalog(account, body, now)
	snapshot.DurationMS = time.Since(start).Milliseconds()
	return store.SaveCatalogProbe(ctx, account, snapshot)
}

func (s *AccountTestService) readCatalogProbe(ctx context.Context, a *Account) []byte {
	if !catalogTextAccount(a) {
		return nil
	}
	req, err := s.buildUpstreamModelsRequest(ctx, a)
	if err != nil || req == nil || req.Method != http.MethodGet {
		return nil
	}
	body, err := s.readModelsResponseLimited(req, a, min(resolveModelsListReadLimit(s.cfg), 512<<10))
	if err != nil {
		return nil
	}
	return body
}

func catalogIDs(a *Account, body []byte) []string {
	// A partial page, malformed item or error envelope is not evidence of removal.
	var page struct {
		Data      []json.RawMessage `json:"data"`
		Models    []json.RawMessage `json:"models"`
		More      bool              `json:"has_more"`
		MoreCamel bool              `json:"hasMore"`
		Next      string            `json:"next_page_token"`
		NextCamel string            `json:"nextPageToken"`
		Cursor    string            `json:"next_cursor"`
		NextPage  any               `json:"next"`
		Error     any               `json:"error"`
		Total     int               `json:"total"`
	}
	if json.Unmarshal(body, &page) != nil || page.Error != nil || page.More || page.MoreCamel || page.Next != "" || page.NextCamel != "" || page.Cursor != "" || page.NextPage != nil {
		return nil
	}
	extract := extractUpstreamModelIDs
	if a.IsGrok() {
		extract = extractGrokUpstreamModelIDs
	}
	ids, err := extract(body)
	if err != nil || len(ids) == 0 || len(ids) > catalogMaxIDs || len(ids) != len(page.Data)+len(page.Models) || page.Total > len(ids) {
		return nil
	}
	var textIDs []string
	for _, id := range ids {
		if !catalogTextID(id) {
			continue
		}
		if len(id) > 160 || strings.ContainsAny(id, "\t\n\r ") {
			return nil
		}
		textIDs = append(textIDs, id)
	}
	sort.Strings(textIDs)
	return textIDs
}

func evaluateCatalog(a *Account, body []byte, now time.Time) *CatalogProbeSnapshot {
	prev := savedCatalog(a)
	snap := &CatalogProbeSnapshot{
		Models: prev.Models, Changes: prev.Changes, SyncedAt: prev.SyncedAt,
		CheckedAt: now.UTC().Format(time.RFC3339),
		NextAt:    now.UTC().Add(time.Hour).Format(time.RFC3339),
		Status:    "incomplete", Bytes: len(body), Seen: prev.Seen,
	}
	if len(body) == 0 {
		snap.Status = "failed"
	}
	if until, err := time.Parse(time.RFC3339, prev.Until); err == nil && now.Before(until) {
		snap.Until = prev.Until
		snap.Paused = prev.Paused
	}
	ids := catalogIDs(a, body)
	if len(ids) == 0 {
		return snap
	}
	targets := make(map[string]bool)
	raw, _ := a.Credentials["model_mapping"].(map[string]any)
	for from, value := range raw {
		to, _ := value.(string)
		if to != "" && len(to) <= 160 && !strings.ContainsAny(from+to, "*?") && catalogTextID(to) && catalogTextID(from) {
			targets[to] = true
		}
	}
	if len(targets) > catalogMaxIDs {
		return snap
	}
	present := make(map[string]bool)
	var pending []string
	for _, id := range ids {
		present[id] = true
		if !targets[id] {
			pending = append(pending, id)
		}
	}
	var missing []string
	for target := range targets {
		if !present[target] {
			missing = append(missing, target)
		}
	}
	snap.Count = len(ids)
	// Large drops and unrelated lists often indicate a different scope or a partial result.
	if len(missing)*2 > len(targets) {
		return snap
	}
	snap.Status = "ok"
	snap.recordChanges(ids, now)
	snap.Until = ""
	snap.Paused = nil
	snap.Seen = make(map[string]bool)
	for target := range targets {
		if present[target] || prev.Seen[target] {
			snap.Seen[target] = true
		}
	}
	sort.Strings(pending)
	sort.Strings(missing)
	snap.Pending = pending
	snap.Missing = missing
	// Auto-skip only validated Anthropic routes. Other adapters are observation-only.
	last, err := time.Parse(time.RFC3339, prev.CheckedAt)
	if prev.Until != "" && now.Sub(last) < time.Hour {
		for _, id := range missing {
			if prev.Paused[id] && prev.Until > snap.CheckedAt {
				if snap.Paused == nil {
					snap.Paused = make(map[string]bool)
				}
				snap.Until, snap.Paused[id] = prev.Until, true
			}
		}
	}
	if a.Platform != PlatformAnthropic || prev.Status != "ok" || err != nil || now.Sub(last) < time.Hour || now.Sub(last) > 90*time.Minute {
		return snap
	}
	for _, id := range prev.Missing {
		if targets[id] && !present[id] && prev.Seen[id] {
			if snap.Paused == nil {
				snap.Paused = make(map[string]bool)
				snap.Until = now.UTC().Add(75 * time.Minute).Format(time.RFC3339)
			}
			snap.Paused[id] = true
		}
	}
	return snap
}

func (a *Account) catalogModelPaused(requested string) bool {
	if a.Platform != PlatformAnthropic || a.Type != AccountTypeAPIKey || a.Extra[CatalogProbeEnabledKey] != true {
		return false
	}
	snap, _ := a.Extra[CatalogProbeKey].(map[string]any)
	paused, _ := snap["paused"].(map[string]any)
	if len(paused) == 0 || paused[a.GetMappedModel(requested)] != true {
		return false
	}
	raw, _ := snap["until"].(string)
	until, err := time.Parse(time.RFC3339, raw)
	return err == nil && time.Now().Before(until)
}
