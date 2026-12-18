package google

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"
)

type allDayPage struct {
	TimeZone      string `json:"timeZone"`
	NextPageToken string `json:"nextPageToken"`
	Items         []struct {
		Status string `json:"status"`
		Start  struct {
			Date string `json:"date"`
		} `json:"start"`
		End struct {
			Date string `json:"date"`
		} `json:"end"`
		Attendees []struct {
			Self           bool   `json:"self"`
			ResponseStatus string `json:"responseStatus"`
		} `json:"attendees"`
	} `json:"items"`
}

// Include all-day events even when marked as free, which FreeBusy omits.
// Request only dates and participation status, without titles or descriptions.
func (c *Client) allDayBusy(ctx context.Context, client *http.Client, calendarIDs []string, startAt, endAt time.Time) ([]BusyInterval, error) {
	busy := make([]BusyInterval, 0)
	for _, calendarID := range calendarIDs {
		query := url.Values{
			"timeMin": {startAt.Format(time.RFC3339)}, "timeMax": {endAt.Format(time.RFC3339)},
			"singleEvents": {"true"}, "showDeleted": {"false"},
			"maxResults": {"2500"}, "maxAttendees": {"1"},
			"fields": {"timeZone,nextPageToken,items(status,start(date),end(date),attendees(self,responseStatus))"},
		}
		for {
			endpoint := c.calendarAPIBaseURL + "/calendars/" + url.PathEscape(calendarID) + "/events?" + query.Encode()
			page, err := readAllDayPage(ctx, client, endpoint)
			if err != nil {
				return nil, err
			}
			for _, event := range page.Items {
				if event.Start.Date == "" || event.Status == "cancelled" {
					continue
				}
				declined := false
				for _, attendee := range event.Attendees {
					if attendee.Self && attendee.ResponseStatus == "declined" {
						declined = true
					}
				}
				if declined {
					continue
				}
				// The response defaults to the calendar's timezone. Date-only
				// events end at midnight on the exclusive end date, including DST.
				loc, err := time.LoadLocation(page.TimeZone)
				if err != nil || page.TimeZone == "" {
					return nil, &CalendarError{Kind: "temporarily_unavailable"}
				}
				start, startErr := time.ParseInLocation(time.DateOnly, event.Start.Date, loc)
				end, endErr := time.ParseInLocation(time.DateOnly, event.End.Date, loc)
				if startErr != nil || endErr != nil || !start.Before(end) {
					return nil, &CalendarError{Kind: "temporarily_unavailable"}
				}
				if start.Before(startAt) {
					start = startAt
				}
				if end.After(endAt) {
					end = endAt
				}
				if start.Before(end) {
					busy = append(busy, BusyInterval{StartAt: start.UTC(), EndAt: end.UTC()})
				}
			}
			if page.NextPageToken == "" {
				break
			}
			query.Set("pageToken", page.NextPageToken)
		}
	}
	return busy, nil
}

func readAllDayPage(ctx context.Context, client *http.Client, endpoint string) (allDayPage, error) {
	var page allDayPage
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return page, err
	}
	response, err := client.Do(request)
	if err != nil {
		return page, calendarTransportError(err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return page, calendarResponseError(response.StatusCode, body)
	}
	if err := json.NewDecoder(response.Body).Decode(&page); err != nil {
		return page, &CalendarError{Kind: "temporarily_unavailable"}
	}
	return page, nil
}
