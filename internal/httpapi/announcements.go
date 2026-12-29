package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// Announcements: an admin publishes a Markdown notice from the console, and
// every signed-in user sees the latest one as a popup until they dismiss it.
// A dismissal remembers the announcement ID, so the popup returns only when a
// newer announcement is published, or when an edit asks to show it again.
// System settings (company name and icon, registration switch, cloud project
// switch) live here too — they share the admin settings page.

const (
	announcementTitleMax   = 200
	announcementContentMax = 16 << 10
	announcementListLimit  = 100

	companyNameKey = "company_name"
	companyIconKey = "company_icon"
	companyNameMax = 40 // characters
	// The console scales an upload down to 128×128 before sending it. The icon
	// sits in system_settings, which every retrieval reads, so it stays small.
	companyIconMax    = 64 << 10
	companyIconMaxPx  = 256
	companyIconPrefix = "data:image/png;base64,"
)

type branding struct{ name, icon string }

// branding is the operator's own name and icon, shown next to the BCE mark on
// the public pages and in the console; both are empty until configured.
func (s *Server) branding(ctx context.Context) branding {
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		s.logger.Warn("company name lookup failed", "error", err)
	}
	return branding{name: values[companyNameKey], icon: values[companyIconKey]}
}

// validCompanyIcon accepts a PNG data URL only: the icon is served to
// signed-out visitors, so nothing that can carry markup may be stored.
func validCompanyIcon(icon string) bool {
	encoded, ok := strings.CutPrefix(icon, companyIconPrefix)
	if !ok || len(icon) > companyIconMax {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return false
	}
	img, err := png.DecodeConfig(bytes.NewReader(raw))
	return err == nil && img.Width <= companyIconMaxPx && img.Height <= companyIconMaxPx
}

// getSystemSettings backs the "System settings" page: the effective
// company name and icon, the registration switch plus whether SMTP is configured (without SMTP the email
// signup entry stays hidden even when the switch is on), and the switch that
// allows creating CI projects.
func (s *Server) getSystemSettings(w http.ResponseWriter, r *http.Request) {
	brand := s.branding(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"company_name":         brand.name,
		"company_icon":         brand.icon,
		"registration_enabled": s.registrationEnabled(r.Context()),
		"smtp_configured":      s.smtpConfigured(),
		"ci_projects_enabled":  s.ciProjectsEnabled(r.Context()),
	})
}

func (s *Server) updateSystemSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RegistrationEnabled *bool `json:"registration_enabled"`
		CIProjectsEnabled   *bool `json:"ci_projects_enabled"`
		// An empty string clears the name or the icon.
		CompanyName *string `json:"company_name"`
		CompanyIcon *string `json:"company_icon"`
	}
	if !decode(w, r, &req) {
		return
	}
	brand, audited := map[string]string{}, map[string]any{}
	if req.CompanyName != nil {
		name := strings.Join(strings.Fields(*req.CompanyName), " ")
		if utf8.RuneCountInString(name) > companyNameMax {
			writeError(w, http.StatusBadRequest, "company name can have at most 40 characters")
			return
		}
		brand[companyNameKey], audited["company_name"] = name, name
	}
	if req.CompanyIcon != nil {
		if *req.CompanyIcon != "" && !validCompanyIcon(*req.CompanyIcon) {
			writeError(w, http.StatusBadRequest, "company icon must be a small PNG image")
			return
		}
		brand[companyIconKey], audited["company_icon"] = *req.CompanyIcon, *req.CompanyIcon != ""
	}
	if len(brand) > 0 {
		if err := s.store.SetSettings(r.Context(), brand); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.audit(r.Context(), currentUser(r), "system_settings.update", "system", "company", "success", audited)
	}
	if req.RegistrationEnabled != nil {
		if err := s.store.SetSettings(r.Context(), map[string]string{"registration_enabled": strconv.FormatBool(*req.RegistrationEnabled)}); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.audit(r.Context(), currentUser(r), "system_settings.update", "system", "registration", "success", map[string]any{"registration_enabled": *req.RegistrationEnabled})
	}
	if req.CIProjectsEnabled != nil {
		if err := s.store.SetSettings(r.Context(), map[string]string{"ci_projects_enabled": strconv.FormatBool(*req.CIProjectsEnabled)}); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.audit(r.Context(), currentUser(r), "system_settings.update", "system", "ci_projects", "success", map[string]any{"ci_projects_enabled": *req.CIProjectsEnabled})
	}
	s.getSystemSettings(w, r)
}

func (s *Server) adminListAnnouncements(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListAnnouncements(r.Context(), announcementListLimit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"announcements": items})
}

// announcementText trims and checks the text of a new or edited announcement,
// answering the request itself when it is not acceptable.
func announcementText(w http.ResponseWriter, title, content string) (string, string, bool) {
	title, content = strings.TrimSpace(title), strings.TrimSpace(content)
	if title == "" || content == "" {
		writeError(w, http.StatusBadRequest, "title and content are required")
		return "", "", false
	}
	if len(title) > announcementTitleMax || len(content) > announcementContentMax {
		writeError(w, http.StatusBadRequest, "announcement is too long")
		return "", "", false
	}
	return title, content, true
}

func (s *Server) adminCreateAnnouncement(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if !decode(w, r, &req) {
		return
	}
	title, content, ok := announcementText(w, req.Title, req.Content)
	if !ok {
		return
	}
	user := currentUser(r)
	a := domain.Announcement{ID: identity.NewID("ann"), Title: title, Content: content, AuthorID: user.ID, Author: user.Username, CreatedAt: time.Now()}
	if err := s.store.CreateAnnouncement(r.Context(), a); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), user, "announcement.publish", "announcement", a.ID, "success", map[string]any{"title": title})
	writeJSON(w, http.StatusCreated, a)
}

// adminUpdateAnnouncement edits a published announcement. With renotify the
// popup returns for users who already closed it; an older announcement never
// pops up either way, because only the latest one does.
func (s *Server) adminUpdateAnnouncement(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title    string `json:"title"`
		Content  string `json:"content"`
		Renotify bool   `json:"renotify"`
	}
	if !decode(w, r, &req) {
		return
	}
	title, content, ok := announcementText(w, req.Title, req.Content)
	if !ok {
		return
	}
	now := time.Now()
	a, err := s.store.UpdateAnnouncement(r.Context(), domain.Announcement{ID: r.PathValue("id"), Title: title, Content: content, UpdatedAt: &now}, req.Renotify)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "announcement not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), "announcement.update", "announcement", a.ID, "success", map[string]any{"title": title, "renotify": req.Renotify})
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) adminDeleteAnnouncement(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteAnnouncement(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "announcement not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), "announcement.delete", "announcement", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// myAnnouncement returns the latest announcement unless the caller already
// dismissed it; null means the console has nothing to pop up. With ?latest=1
// (the topbar bell) the dismissal filter is skipped: dismissing only silences
// the sign-in popup, it must not make the notice unreadable afterwards.
func (s *Server) myAnnouncement(w http.ResponseWriter, r *http.Request) {
	latest, err := s.store.LatestAnnouncement(r.Context())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusOK, map[string]any{"announcement": nil})
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if r.URL.Query().Get("latest") != "1" {
		dismissed, err := s.store.DismissedAnnouncement(r.Context(), currentUser(r).ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if dismissed == latest.ID {
			writeJSON(w, http.StatusOK, map[string]any{"announcement": nil})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"announcement": latest})
}

// dismissAnnouncement records that the caller closed the given announcement;
// the popup stays away until a newer one is published.
func (s *Server) dismissAnnouncement(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	if err := s.store.DismissAnnouncement(r.Context(), currentUser(r).ID, req.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
