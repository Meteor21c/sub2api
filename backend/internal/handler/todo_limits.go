package handler

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Limits are USD spending caps on one key across all its uses. They are
// neither a wallet balance nor an allowance supplied by the calendar.
type todoLimit struct {
	Period  string     `json:"period"`
	Limit   float64    `json:"limit"`
	Used    float64    `json:"used"`
	ResetAt *time.Time `json:"resetAt,omitempty"`
}

func todoLimits(k *service.APIKey) []todoLimit {
	limits := []todoLimit{}
	if k.Quota > 0 {
		limits = append(limits, todoLimit{Period: "total", Limit: k.Quota, Used: k.QuotaUsed})
	}
	add := func(period string, limit, used float64, start *time.Time, window time.Duration) {
		if limit <= 0 {
			return
		}
		row := todoLimit{Period: period, Limit: limit}
		// The gateway lazily starts a new window. Do not use an expired
		// counter or invent an upcoming reset before the next window starts.
		if !service.IsWindowExpired(start, window) {
			reset := start.Add(window).UTC()
			row.Used, row.ResetAt = used, &reset
		}
		limits = append(limits, row)
	}
	add("5h", k.RateLimit5h, k.Usage5h, k.Window5hStart, service.RateLimitWindow5h)
	add("1d", k.RateLimit1d, k.Usage1d, k.Window1dStart, service.RateLimitWindow1d)
	add("7d", k.RateLimit7d, k.Usage7d, k.Window7dStart, service.RateLimitWindow7d)
	return limits
}

// Only the signed-in provider page sees these names, IDs and restrictions.
type todoKeyChoice struct {
	todoChoice
	Limits     []todoLimit `json:"limits"`
	Restricted bool        `json:"restricted,omitempty"`
	Expires    *time.Time  `json:"expiresAt,omitempty"`
}

// Read active keys once per page, not once per available group. Some accounts
// have more keys than can fit in a single page. Include only the requested
// group's metadata when loading models.
func (h *TodoOAuth) existingKeys(ctx context.Context, uid, groupID int64) (map[int64]bool, []todoKeyChoice, error) {
	groups := make(map[int64]bool)
	choices := []todoKeyChoice{}
	filters := service.APIKeyListFilters{Status: service.StatusActive}
	if groupID != 0 {
		filters.GroupID = &groupID
	}
	params := pagination.PaginationParams{Page: 1, PageSize: 1000, SortBy: "created_at", SortOrder: "desc"}
	for {
		keys, page, err := h.keys.List(ctx, uid, params, filters)
		if err != nil {
			return nil, nil, err
		}
		for i := range keys {
			k := &keys[i]
			if k.GroupID == nil || *k.GroupID <= 0 || (groupID != 0 && *k.GroupID != groupID) || !todoKeyOK(k, uid, *k.GroupID) {
				continue
			}
			groups[*k.GroupID] = true
			if groupID != 0 {
				choices = append(choices, todoKeyChoice{
					todoChoice: todoChoice{k.ID, k.Name}, Limits: todoLimits(k), Expires: k.ExpiresAt,
					Restricted: len(k.IPWhitelist) > 0 || len(k.IPBlacklist) > 0,
				})
			}
		}
		if page == nil || params.Page >= page.Pages || len(keys) == 0 {
			return groups, choices, nil
		}
		params.Page++
	}
}
