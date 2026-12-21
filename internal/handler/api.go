package handler

import (
	"net/http"

	"github.com/astalum/vacaro-back/internal/auth"
	appmiddleware "github.com/astalum/vacaro-back/internal/middleware"
	"github.com/astalum/vacaro-back/internal/service"
)

type API struct {
	service      *service.Service
	sessions     *auth.Manager
	oauthStates  *auth.OAuthStateManager
	publicAppURL string
}

func NewAPI(service *service.Service, sessions *auth.Manager, oauthStates *auth.OAuthStateManager, publicAppURL string) *API {
	return &API{service: service, sessions: sessions, oauthStates: oauthStates, publicAppURL: publicAppURL}
}

func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/guest-sessions", a.createGuestSession)
	mux.HandleFunc("POST /api/v1/response-sessions", a.createResponseSession)
	// Clearing cookies is idempotent and still protected by the global CSRF middleware.
	mux.HandleFunc("DELETE /api/v1/session", a.deleteSession)
	mux.HandleFunc("GET /api/v1/invitations/{invite_token}", a.getInvitation)
	mux.HandleFunc("GET /api/v1/auth/google/start", a.startGoogleLogin)
	mux.HandleFunc("GET /api/v1/auth/google/callback", a.completeGoogleLogin)
	mux.HandleFunc("GET /api/v1/integrations/google-calendar/callback", a.completeGoogleCalendar)

	authenticated := func(handler http.HandlerFunc) http.Handler {
		return appmiddleware.Authenticate(a.sessions, handler)
	}
	eventAuthenticated := func(handler http.HandlerFunc) http.Handler {
		return appmiddleware.AuthenticateEvent(a.sessions, handler)
	}
	mux.Handle("POST /api/v1/integrations/icloud-calendar", authenticated(a.connectICloud))
	mux.Handle("GET /api/v1/integrations/icloud-calendar/calendars", authenticated(a.listICloudCalendars))
	mux.Handle("DELETE /api/v1/integrations/icloud-calendar", authenticated(a.disconnectICloud))
	mux.Handle("POST /api/v1/events/{event_id}/icloud-calendar-availability/preview", authenticated(a.previewICloud))
	mux.Handle("GET /api/v1/events/{event_id}/icloud-confirmation-calendar", authenticated(a.getICloudCalendarStatus))
	mux.Handle("POST /api/v1/events/{event_id}/icloud-confirmation-calendar", authenticated(a.syncICloudCalendar))
	mux.Handle("GET /api/v1/integrations/calendar-preference", authenticated(a.getCalendarPreference))
	mux.Handle("PUT /api/v1/integrations/calendar-preference", authenticated(a.setCalendarPreference))
	mux.Handle("GET /api/v1/me", authenticated(a.getMe))
	mux.Handle("PATCH /api/v1/me", authenticated(a.updateMe))
	mux.Handle("PUT /api/v1/me/availability-default", authenticated(a.setAvailabilityDefault))
	mux.Handle("POST /api/v1/events", authenticated(a.createEvent))
	mux.Handle("GET /api/v1/events", authenticated(a.listEvents))
	mux.Handle("GET /api/v1/events/{event_id}", eventAuthenticated(a.getEvent))
	mux.Handle("PATCH /api/v1/events/{event_id}", authenticated(a.updateEvent))
	mux.Handle("PATCH /api/v1/events/{event_id}/results-visibility", authenticated(a.updateResultsVisibility))
	mux.Handle("DELETE /api/v1/events/{event_id}", authenticated(a.cancelEvent))
	mux.Handle("POST /api/v1/events/{event_id}/invite-token", authenticated(a.rotateInviteToken))
	mux.Handle("PUT /api/v1/events/{event_id}/confirmation", authenticated(a.confirmEvent))
	mux.Handle("DELETE /api/v1/events/{event_id}/confirmation", authenticated(a.reopenEvent))
	mux.Handle("GET /api/v1/events/{event_id}/confirmation-calendar", authenticated(a.getConfirmationCalendar))
	mux.Handle("POST /api/v1/events/{event_id}/confirmation-calendar", authenticated(a.syncConfirmationCalendar))
	mux.Handle("GET /api/v1/events/{event_id}/groups", authenticated(a.listGroups))
	mux.Handle("POST /api/v1/events/{event_id}/groups", authenticated(a.createGroup))
	mux.Handle("GET /api/v1/events/{event_id}/groups/{group_id}", authenticated(a.getGroup))
	mux.Handle("PATCH /api/v1/events/{event_id}/groups/{group_id}", authenticated(a.updateGroup))
	mux.Handle("DELETE /api/v1/events/{event_id}/groups/{group_id}", authenticated(a.deleteGroup))
	mux.Handle("PUT /api/v1/events/{event_id}/groups/{group_id}/members", authenticated(a.replaceGroupMembers))
	mux.Handle("GET /api/v1/events/{event_id}/groups/{group_id}/availability", authenticated(a.listGroupAvailability))
	mux.Handle("GET /api/v1/events/{event_id}/groups/{group_id}/candidates", authenticated(a.listGroupCandidates))
	mux.Handle("PUT /api/v1/events/{event_id}/groups/{group_id}/confirmation", authenticated(a.confirmGroup))
	mux.Handle("DELETE /api/v1/events/{event_id}/groups/{group_id}/confirmation", authenticated(a.reopenGroup))
	mux.Handle("POST /api/v1/invitations/{invite_token}/participants", authenticated(a.joinEvent))
	mux.Handle("GET /api/v1/events/{event_id}/participants", authenticated(a.listParticipants))
	mux.Handle("DELETE /api/v1/events/{event_id}/participants/me", authenticated(a.leaveEvent))
	mux.Handle("GET /api/v1/events/{event_id}/my-availability", eventAuthenticated(a.getOwnAvailability))
	mux.Handle("PUT /api/v1/events/{event_id}/my-availability", eventAuthenticated(a.replaceAvailability))
	mux.Handle("GET /api/v1/events/{event_id}/response-user", eventAuthenticated(a.getResponseUser))
	mux.Handle("POST /api/v1/events/{event_id}/response-edit-link", eventAuthenticated(a.issueResponseEditLink))
	mux.Handle("POST /api/v1/events/{event_id}/my-availability/copy", authenticated(a.copyOwnAvailability))
	mux.Handle("GET /api/v1/events/{event_id}/availability", authenticated(a.listAvailability))
	mux.Handle("GET /api/v1/events/{event_id}/candidates", authenticated(a.listCandidates))
	mux.Handle("POST /api/v1/integrations/google-calendar", authenticated(a.startGoogleCalendar))
	mux.Handle("GET /api/v1/integrations/google-calendar/calendars", authenticated(a.listGoogleCalendars))
	mux.Handle("DELETE /api/v1/integrations/google-calendar", authenticated(a.disconnectGoogleCalendar))
	mux.Handle("POST /api/v1/events/{event_id}/google-calendar-availability/preview", authenticated(a.previewGoogleCalendarAvailability))
}

func currentUserID(r *http.Request) string {
	session, _ := auth.FromContext(r.Context())
	return session.UserID
}
