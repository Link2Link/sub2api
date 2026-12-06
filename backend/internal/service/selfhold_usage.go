package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

const (
	selfHoldPanelURL      = "selfhold_panel_url"
	selfHoldPanelUser     = "selfhold_panel_username"
	selfHoldPanelPassword = "selfhold_panel_password"
)

// Model discovery and inference use the ordinary Anthropic API-key account path.
func (a *Account) isSelfHold() bool {
	return a != nil && a.Platform == PlatformAnthropic && a.Type == AccountTypeAPIKey && a.GetCredential("account_mode") == "selfhold"
}

func selfHoldUsageEndpoint(raw string) (string, error) {
	invalid := infraerrors.BadRequest("SELFHOLD_PANEL_URL", "SelfHold requires a public HTTP(S) panel URL without embedded credentials, query or fragment")
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || isBlockedHostname(u.Hostname()) {
		return "", invalid
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && isPrivateIP(ip) {
		return "", invalid
	}
	base, err := urlvalidator.ValidateHTTPURL(raw, true, urlvalidator.ValidationOptions{})
	if err != nil {
		return "", invalid
	}
	return base + "/api/usage/all", nil
}

func validateSelfHoldAccount(a *Account) error {
	if a.GetCredential("account_mode") != "selfhold" {
		return nil
	}
	if !a.isSelfHold() {
		return infraerrors.BadRequest("SELFHOLD_ACCOUNT_TYPE", "SelfHold requires an Anthropic API key account")
	}
	if _, err := selfHoldUsageEndpoint(a.GetCredential(selfHoldPanelURL)); err != nil {
		return err
	}
	user, userOK := a.Credentials[selfHoldPanelUser].(string)
	pass, passOK := a.Credentials[selfHoldPanelPassword].(string)
	if !userOK || strings.TrimSpace(user) == "" || strings.Contains(user, ":") || !passOK || pass == "" {
		return infraerrors.BadRequest("SELFHOLD_PANEL_AUTH", "SelfHold requires a panel username and password")
	}
	return nil
}

// The panel has its own credential and destination. Do not forward either
// gateway headers or panel credentials across a redirect.
var selfHoldHTTPClient = &http.Client{
	Timeout:       10 * time.Second,
	Transport:     &http.Transport{DialContext: safeDialContext, IdleConnTimeout: 60 * time.Second, MaxIdleConns: 32},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func fetchSelfHoldUsage(ctx context.Context, account *Account, client *http.Client) (*UsageInfo, error) {
	if err := validateSelfHoldAccount(account); err != nil {
		return nil, err
	}
	endpoint, err := selfHoldUsageEndpoint(account.GetCredential(selfHoldPanelURL))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid SelfHold panel request")
	}
	req.SetBasicAuth(account.GetCredential(selfHoldPanelUser), account.GetCredential(selfHoldPanelPassword))
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("could not reach SelfHold usage panel")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("SelfHold usage panel returned HTTP %d", resp.StatusCode)
	}
	const maxBody = 2 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return nil, errors.New("could not read SelfHold usage response")
	}
	return parseSelfHoldUsage(body)
}

type selfHoldWindow struct {
	Utilization *float64   `json:"utilization"`
	Precise     *float64   `json:"utilization_precise"`
	ResetsAt    *time.Time `json:"resets_at"`
}

func (w selfHoldWindow) progress() *UsageProgress {
	percent := w.Precise
	if percent == nil {
		percent = w.Utilization
	}
	if percent == nil || *percent < 0 {
		return nil
	}
	p := &UsageProgress{Utilization: *percent, ResetsAt: w.ResetsAt}
	if w.ResetsAt != nil {
		p.RemainingSeconds = max(0, int(time.Until(*w.ResetsAt).Seconds()))
	}
	return p
}

func parseSelfHoldUsage(body []byte) (*UsageInfo, error) {
	var panel struct {
		Active    string     `json:"active"`
		FetchedAt *time.Time `json:"fetched_at"`
		Accounts  []struct {
			ID     string          `json:"id"`
			Active bool            `json:"active"`
			Usage  json.RawMessage `json:"usage"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(body, &panel); err != nil {
		return nil, errors.New("invalid SelfHold panel response")
	}
	for _, a := range panel.Accounts {
		if (panel.Active != "" && panel.Active != a.ID) || (panel.Active == "" && !a.Active) {
			continue
		}
		var usage struct {
			FiveHour selfHoldWindow `json:"five_hour"`
			SevenDay selfHoldWindow `json:"seven_day"`
			Limits   []struct {
				Kind     string     `json:"kind"`
				Group    string     `json:"group"`
				Percent  *float64   `json:"percent"`
				Precise  *float64   `json:"percent_precise"`
				ResetsAt *time.Time `json:"resets_at"`
				Scope    struct {
					Model struct {
						DisplayName string `json:"display_name"`
					} `json:"model"`
					Surface any `json:"surface"`
				} `json:"scope"`
			} `json:"limits"`
			Meta struct {
				FetchedAt *time.Time `json:"fetched_at"`
				Stale     bool       `json:"stale"`
			} `json:"_meta"`
		}
		if err := json.Unmarshal(a.Usage, &usage); err != nil {
			return nil, errors.New("invalid usage for the active SelfHold panel account")
		}
		info := &UsageInfo{Source: "active", UpdatedAt: panel.FetchedAt, FiveHour: usage.FiveHour.progress(), SevenDay: usage.SevenDay.progress()}
		if usage.Meta.FetchedAt != nil {
			info.UpdatedAt = usage.Meta.FetchedAt
		}
		if usage.Meta.Stale {
			info.Error = "SelfHold panel returned a stale snapshot"
		}
		for _, l := range usage.Limits {
			if l.Kind == "weekly_scoped" && l.Group == "weekly" && l.Scope.Model.DisplayName == "Fable" && l.Scope.Surface == nil {
				info.SevenDayFable = (selfHoldWindow{Utilization: l.Percent, Precise: l.Precise, ResetsAt: l.ResetsAt}).progress()
				if info.SevenDayFable != nil {
					break
				}
			}
		}
		if info.FiveHour == nil && info.SevenDay == nil && info.SevenDayFable == nil {
			return nil, errors.New("SelfHold panel has no quota data for its active account")
		}
		return info, nil
	}
	return nil, errors.New("SelfHold panel has no active account")
}
