package google

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
	googleoauth "golang.org/x/oauth2/google"
	"google.golang.org/api/idtoken"
)

const (
	calendarFreeBusyScope   = "https://www.googleapis.com/auth/calendar.events.freebusy"
	calendarListScope       = "https://www.googleapis.com/auth/calendar.calendarlist.readonly"
	CalendarAppCreatedScope = "https://www.googleapis.com/auth/calendar.app.created"
	calendarAPIBaseURL      = "https://www.googleapis.com/calendar/v3"
)

type Config struct {
	ClientID            string
	ClientSecret        string
	LoginRedirectURL    string
	CalendarRedirectURL string
}

type Identity struct {
	Subject string
	Email   string
	Name    string
}

type BusyInterval struct {
	StartAt time.Time
	EndAt   time.Time
}

type Calendar struct {
	ID              string
	Summary         string
	Primary         bool
	Selected        bool
	BackgroundColor string
}

type CalendarEvent struct {
	CalendarID  string
	ID          string
	Summary     string
	Description string
	StartAt     time.Time
	EndAt       time.Time
	TimeZone    string
}

type Client struct {
	login              oauth2.Config
	calendar           oauth2.Config
	clientID           string
	calendarAPIBaseURL string
}

func New(config Config) *Client {
	return &Client{
		clientID:           config.ClientID,
		calendarAPIBaseURL: calendarAPIBaseURL,
		login: oauth2.Config{
			ClientID: config.ClientID, ClientSecret: config.ClientSecret, RedirectURL: config.LoginRedirectURL,
			Endpoint: googleoauth.Endpoint, Scopes: []string{"openid", "email", "profile"},
		},
		calendar: oauth2.Config{
			ClientID: config.ClientID, ClientSecret: config.ClientSecret, RedirectURL: config.CalendarRedirectURL,
			Endpoint: googleoauth.Endpoint, Scopes: []string{calendarFreeBusyScope, calendarListScope, CalendarAppCreatedScope},
		},
	}
}

func (c *Client) LoginAuthURL(state, nonce, verifier string) string {
	return c.login.AuthCodeURL(state, oauth2.SetAuthURLParam("nonce", nonce), oauth2.S256ChallengeOption(verifier))
}

func (c *Client) ExchangeIdentity(ctx context.Context, code, expectedNonce, verifier string) (Identity, error) {
	if !validPKCEVerifier(verifier) {
		return Identity{}, errors.New("invalid PKCE verifier")
	}
	token, err := c.login.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return Identity{}, fmt.Errorf("exchange Google login code: %w", err)
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return Identity{}, errors.New("Google response did not contain an ID token")
	}
	payload, err := idtoken.Validate(ctx, rawIDToken, c.clientID)
	if err != nil {
		return Identity{}, fmt.Errorf("validate Google ID token: %w", err)
	}
	nonce, _ := payload.Claims["nonce"].(string)
	if nonce == "" || nonce != expectedNonce {
		return Identity{}, errors.New("Google ID token nonce did not match")
	}
	email, _ := payload.Claims["email"].(string)
	verified, _ := payload.Claims["email_verified"].(bool)
	if email == "" || !verified || payload.Subject == "" {
		return Identity{}, errors.New("Google account did not provide a verified identity")
	}
	name, _ := payload.Claims["name"].(string)
	if strings.TrimSpace(name) == "" {
		name = email
	}
	return Identity{Subject: payload.Subject, Email: email, Name: name}, nil
}

func (c *Client) CalendarAuthURL(state, verifier string) string {
	return c.calendar.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent"), oauth2.S256ChallengeOption(verifier))
}

func (c *Client) ExchangeCalendar(ctx context.Context, code, verifier string) (string, []string, error) {
	if !validPKCEVerifier(verifier) {
		return "", nil, errors.New("invalid PKCE verifier")
	}
	token, err := c.calendar.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return "", nil, fmt.Errorf("exchange Google Calendar code: %w", err)
	}
	if token.RefreshToken == "" {
		return "", nil, errors.New("Google response did not contain a refresh token")
	}
	scopes := []string{calendarFreeBusyScope, calendarListScope, CalendarAppCreatedScope}
	if grantedScopes, ok := token.Extra("scope").(string); ok && strings.TrimSpace(grantedScopes) != "" {
		scopes = strings.Fields(grantedScopes)
	}
	if !hasScope(scopes, calendarListScope, "https://www.googleapis.com/auth/calendar.calendarlist", "https://www.googleapis.com/auth/calendar", "https://www.googleapis.com/auth/calendar.readonly") ||
		!hasScope(scopes, calendarFreeBusyScope, "https://www.googleapis.com/auth/calendar.freebusy", "https://www.googleapis.com/auth/calendar", "https://www.googleapis.com/auth/calendar.readonly") {
		return "", nil, &CalendarError{Kind: "permission_required", Status: http.StatusForbidden}
	}
	return token.RefreshToken, scopes, nil
}

func (c *Client) ListCalendars(ctx context.Context, refreshToken string) ([]Calendar, error) {
	client := c.calendar.Client(ctx, &oauth2.Token{RefreshToken: refreshToken})
	calendars := make([]Calendar, 0)
	pageToken := ""
	for {
		endpoint, _ := url.Parse(c.calendarAPIBaseURL + "/users/me/calendarList")
		query := endpoint.Query()
		query.Set("minAccessRole", "reader")
		query.Set("showDeleted", "false")
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		endpoint.RawQuery = query.Encode()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			return nil, err
		}
		response, err := client.Do(request)
		if err != nil {
			return nil, calendarTransportError(err)
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
			response.Body.Close()
			return nil, calendarResponseError(response.StatusCode, body)
		}
		var result struct {
			Items []struct {
				ID              string `json:"id"`
				Summary         string `json:"summary"`
				Primary         bool   `json:"primary"`
				Selected        bool   `json:"selected"`
				BackgroundColor string `json:"backgroundColor"`
			} `json:"items"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
			response.Body.Close()
			return nil, err
		}
		response.Body.Close()
		for _, item := range result.Items {
			calendars = append(calendars, Calendar{
				ID: item.ID, Summary: item.Summary, Primary: item.Primary,
				Selected: item.Selected, BackgroundColor: item.BackgroundColor,
			})
		}
		if result.NextPageToken == "" {
			break
		}
		pageToken = result.NextPageToken
	}
	return calendars, nil
}

func (c *Client) FreeBusy(ctx context.Context, refreshToken string, calendarIDs []string, startAt, endAt time.Time, timeZone string) ([]BusyInterval, error) {
	items := make([]map[string]string, len(calendarIDs))
	for i, id := range calendarIDs {
		items[i] = map[string]string{"id": id}
	}
	payload, err := json.Marshal(map[string]any{
		"timeMin": startAt.Format(time.RFC3339), "timeMax": endAt.Format(time.RFC3339),
		"timeZone": timeZone, "items": items,
	})
	if err != nil {
		return nil, err
	}
	client := c.calendar.Client(ctx, &oauth2.Token{RefreshToken: refreshToken})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.calendarAPIBaseURL+"/freeBusy", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, calendarTransportError(err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return nil, calendarResponseError(response.StatusCode, body)
	}
	var result struct {
		Calendars map[string]struct {
			Busy []struct {
				Start time.Time `json:"start"`
				End   time.Time `json:"end"`
			} `json:"busy"`
			Errors []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"calendars"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return nil, err
	}
	busy := make([]BusyInterval, 0)
	for _, calendarID := range calendarIDs {
		calendar, ok := result.Calendars[calendarID]
		if !ok {
			return nil, &CalendarError{Kind: "calendar_unavailable"}
		}
		if len(calendar.Errors) > 0 {
			for _, item := range calendar.Errors {
				if item.Reason != "notFound" && item.Reason != "forbidden" {
					return nil, &CalendarError{Kind: "temporarily_unavailable"}
				}
			}
			return nil, &CalendarError{Kind: "calendar_unavailable"}
		}
		for _, interval := range calendar.Busy {
			busy = append(busy, BusyInterval{StartAt: interval.Start.UTC(), EndAt: interval.End.UTC()})
		}
	}
	allDay, err := c.allDayBusy(ctx, client, calendarIDs, startAt, endAt)
	if err != nil {
		return nil, err
	}
	return append(busy, allDay...), nil
}

func (c *Client) UpsertCalendarEvent(ctx context.Context, refreshToken string, event CalendarEvent) error {
	if !validDestinationCalendarID(event.CalendarID) {
		return errors.New("dedicated calendar ID is required")
	}
	payload, err := json.Marshal(map[string]any{
		"id":          event.ID,
		"summary":     event.Summary,
		"description": event.Description,
		"start": map[string]string{
			"dateTime": event.StartAt.Format(time.RFC3339),
			"timeZone": event.TimeZone,
		},
		"end": map[string]string{
			"dateTime": event.EndAt.Format(time.RFC3339),
			"timeZone": event.TimeZone,
		},
	})
	if err != nil {
		return err
	}
	client := c.calendar.Client(ctx, &oauth2.Token{RefreshToken: refreshToken})
	endpoint := c.calendarAPIBaseURL + "/calendars/" + url.PathEscape(event.CalendarID) + "/events?sendUpdates=none"
	status, responseBody, err := doCalendarRequest(ctx, client, http.MethodPost, endpoint, payload)
	if err != nil {
		return calendarTransportError(err)
	}
	if status == http.StatusConflict {
		endpoint = c.calendarAPIBaseURL + "/calendars/" + url.PathEscape(event.CalendarID) + "/events/" + url.PathEscape(event.ID) + "?sendUpdates=none"
		status, responseBody, err = doCalendarRequest(ctx, client, http.MethodPut, endpoint, payload)
		if err != nil {
			return calendarTransportError(err)
		}
	}
	if status < 200 || status >= 300 {
		return calendarResponseError(status, responseBody)
	}
	return nil
}

func (c *Client) DeleteCalendarEvent(ctx context.Context, refreshToken, calendarID, eventID string) error {
	if !validDestinationCalendarID(calendarID) {
		return errors.New("dedicated calendar ID is required")
	}
	client := c.calendar.Client(ctx, &oauth2.Token{RefreshToken: refreshToken})
	endpoint := c.calendarAPIBaseURL + "/calendars/" + url.PathEscape(calendarID) + "/events/" + url.PathEscape(eventID) + "?sendUpdates=none"
	status, responseBody, err := doCalendarRequest(ctx, client, http.MethodDelete, endpoint, nil)
	if err != nil {
		return calendarTransportError(err)
	}
	if status == http.StatusNotFound || status == http.StatusGone {
		return nil
	}
	if status < 200 || status >= 300 {
		return calendarResponseError(status, responseBody)
	}
	return nil
}

func doCalendarRequest(ctx context.Context, client *http.Client, method, endpoint string, payload []byte) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 4096))
	if err != nil {
		return 0, nil, err
	}
	return response.StatusCode, responseBody, nil
}

func (c *Client) Revoke(ctx context.Context, refreshToken string) error {
	form := url.Values{"token": []string{refreshToken}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("Google token revocation returned %d", response.StatusCode)
	}
	return nil
}

func hasScope(scopes []string, alternatives ...string) bool {
	for _, scope := range scopes {
		for _, alternative := range alternatives {
			if scope == alternative {
				return true
			}
		}
	}
	return false
}

func validPKCEVerifier(verifier string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	for _, c := range verifier {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' || c == '~' {
			continue
		}
		return false
	}
	return true
}
