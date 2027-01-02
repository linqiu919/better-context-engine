package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
	"github.com/linqiu919/better-context-engine/internal/version"
)

// New releases: once a day the server reads the public release pages of BCE
// and of its client. The requests carry nothing about this deployment, and an
// administrator can switch them off. Administrators see a newer server version
// in the account menu and get it once through the notification channels;
// clients learn the latest client version from a response header.

const (
	updateCheckKey    = "update_check_enabled"
	updateSkippedKey  = "update_skipped"
	updateNotifiedKey = "update_notified"

	serverReleaseURL = "https://api.github.com/repos/linqiu919/better-context-engine/releases/latest"
	clientReleaseURL = "https://api.github.com/repos/linqiu919/bce-tool-rs/releases/latest"

	updateWarmup     = time.Minute
	updateRetry      = time.Hour // also how soon a changed switch is noticed; doubles with each failure
	updateCheckEvery = 24 * time.Hour
	releaseNotesMax  = 16 << 10

	// devVersion is what a build without a release tag reports.
	devVersion = "v0.0.1"

	// lastSilentClient is the newest bce-tool that does not report a version.
	lastSilentClient = "0.0.13"

	clientVersionHeader = "X-BCE-Client-Version"
	clientLatestHeader  = "X-BCE-Client-Latest"
)

// How the deployment is used. A new one waits for its administrator to choose;
// one that already had accounts keeps working without being asked.
const (
	usageModeKey     = "usage_mode"
	usagePending     = "pending"
	usagePersonal    = "personal"
	usageTeam        = "team"
	versionsKey      = "version_history"
	upgradeNoteStays = 30 * 24 * time.Hour
)

type release struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
	URL     string `json:"url"`
}

// clientSeen is the version a user's client last reported; empty for clients
// from before they did.
type clientSeen struct {
	version string
	at      time.Time
}

// installed is a release this deployment has run and since when. The one a new
// deployment starts with has no time: nobody used anything before it.
type installed struct {
	Version string    `json:"version"`
	At      time.Time `json:"at"`
}

func versionHistory(values map[string]string) (history []installed) {
	_ = json.Unmarshal([]byte(values[versionsKey]), &history)
	return history
}

// MarkInstall records whether the deployment is new or was upgraded, and every
// newer release it starts with. A new one opens the setup guide and stores the
// content of model calls from the start; after an upgrade everything stays as
// it was and the administrator decides.
func MarkInstall(ctx context.Context, st store.Store, fresh bool) error {
	values, err := st.GetSettings(ctx)
	if err != nil {
		return err
	}
	changes := map[string]string{}
	if values[usageModeKey] == "" {
		if fresh {
			changes[usageModeKey], changes[setupStateKey], changes[indexer.CallLogContentKey] = usagePending, setupOpen, "true"
		} else {
			changes[usageModeKey] = usagePersonal
		}
	}
	history := versionHistory(values)
	if version.Version != devVersion && (len(history) == 0 || newerVersion(version.Version, history[len(history)-1].Version)) {
		entry := installed{Version: version.Version}
		if !fresh {
			entry.At = time.Now().UTC()
		}
		raw, err := json.Marshal(append(history, entry))
		if err != nil {
			return err
		}
		changes[versionsKey] = string(raw)
	}
	if len(changes) == 0 {
		return nil
	}
	return st.SetSettings(ctx, changes)
}

// newsSince tells whether the user has news to read after an upgrade, and the
// release they know: the last one they read about or, when newer, the one that
// was running when the account was created. Empty is one from before 0.6.0.
func newsSince(user domain.User, values map[string]string) (since string, unread bool) {
	history := versionHistory(values)
	if len(history) == 0 {
		return "", false
	}
	since = user.SeenVersion
	for _, v := range history {
		if !v.At.After(user.CreatedAt) && (since == "" || newerVersion(v.Version, since)) {
			since = v.Version
		}
	}
	current := history[len(history)-1]
	return since, time.Since(current.At) < upgradeNoteStays && (since == "" || newerVersion(current.Version, since))
}

// newsSeen records that the user has read about the running version.
func (s *Server) newsSeen(w http.ResponseWriter, r *http.Request) {
	user, err := s.store.UserByID(r.Context(), currentUser(r).ID)
	if err == nil && version.Version != devVersion {
		user.SeenVersion = version.Version
		err = s.store.UpdateUser(r.Context(), user)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// newerVersion compares "v1.2.3" style versions. Anything else, pre-releases
// included, is never newer.
func newerVersion(candidate, current string) bool {
	a, ok := parseVersion(candidate)
	b, known := parseVersion(current)
	return ok && known && slices.Compare(a[:], b[:]) > 0
}

func parseVersion(v string) (out [3]int, ok bool) {
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func (s *Server) updateLoop() {
	timer := time.NewTimer(updateWarmup)
	defer timer.Stop()
	var next time.Time
	wait := updateRetry
	for {
		select {
		case <-timer.C:
		case <-s.stopCtx.Done():
			return
		}
		switch {
		case !s.updateCheckEnabled(s.stopCtx):
			next, wait = time.Time{}, updateRetry
		case time.Now().Before(next):
		case s.checkReleases(s.stopCtx):
			next, wait = time.Now().Add(updateCheckEvery), updateRetry
		default:
			// A deployment without internet access ends up trying once a day.
			next, wait = time.Now().Add(wait), min(2*wait, updateCheckEvery)
		}
		timer.Reset(updateRetry)
	}
}

func (s *Server) updateCheckEnabled(ctx context.Context) bool {
	values, err := s.store.GetSettings(ctx)
	return err == nil && values[updateCheckKey] != "false"
}

func (s *Server) checkReleases(ctx context.Context) bool {
	server, err := latestRelease(ctx, serverReleaseURL)
	if err != nil {
		s.logger.Info("release check failed", "error", err)
		return false
	}
	client, err := latestRelease(ctx, clientReleaseURL)
	if err != nil {
		s.logger.Info("client release check failed", "error", err)
	}
	s.releaseMu.Lock()
	s.serverRelease = server
	if err == nil {
		s.clientRelease = client
	}
	s.releaseMu.Unlock()
	s.notifyRelease(ctx, server)
	return err == nil
}

func latestRelease(ctx context.Context, address string) (release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "release-check")
	resp, err := externalHTTP.Do(req)
	if err != nil {
		return release{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return release{}, fmt.Errorf("release service answered %d", resp.StatusCode)
	}
	var out struct {
		Tag  string `json:"tag_name"`
		Body string `json:"body"`
		URL  string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return release{}, err
	}
	if _, ok := parseVersion(out.Tag); !ok || !strings.HasPrefix(out.URL, "https://github.com/") {
		return release{}, fmt.Errorf("unexpected release %q", out.Tag)
	}
	if len(out.Body) > releaseNotesMax {
		out.Body = strings.ToValidUTF8(out.Body[:releaseNotesMax], "")
	}
	return release{Version: out.Tag, Notes: out.Body, URL: out.URL}, nil
}

// availableUpdate is the release to offer administrators, or nil.
func (s *Server) availableUpdate(values map[string]string) *release {
	s.releaseMu.Lock()
	latest := s.serverRelease
	s.releaseMu.Unlock()
	if values[updateCheckKey] == "false" || version.Version == devVersion ||
		values[updateSkippedKey] == latest.Version || !newerVersion(latest.Version, version.Version) {
		return nil
	}
	return &latest
}

// notifyRelease tells the notification channels about a release once.
func (s *Server) notifyRelease(ctx context.Context, latest release) {
	values, err := s.store.GetSettings(ctx)
	if err != nil || s.availableUpdate(values) == nil || values[updateNotifiedKey] == latest.Version {
		return
	}
	channels, _, err := s.notifyChannels(ctx)
	if err != nil {
		s.logger.Warn("notification settings lookup failed", "error", err)
		return
	}
	channels = slices.DeleteFunc(channels, func(c notifyChannel) bool { return !c.Enabled })
	if len(channels) == 0 {
		return
	}
	// Recorded first: a channel that fails is better than one told every day.
	if err := s.store.SetSettings(ctx, map[string]string{updateNotifiedKey: latest.Version}); err != nil {
		s.logger.Warn("release notification", "error", err)
		return
	}
	text := "当前版本：" + version.Version + "\n更新说明：" + latest.URL
	for _, c := range channels {
		result, details := "success", map[string]any{"type": c.Type, "name": c.Name, "version": latest.Version}
		if err := c.push(ctx, "BCE 有新版本 "+latest.Version, text); err != nil {
			s.logger.Warn("notification failed", "channel", c.ID, "type", c.Type, "error", err)
			result, details["error"] = "failure", err.Error()
		}
		s.audit(ctx, domain.User{Username: "system"}, "notify_channel.send", "notify_channel", c.ID, result, details)
	}
}

// skipUpdate hides one release from the account menu until a newer one is out.
func (s *Server) skipUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version string `json:"version"`
	}
	if !decode(w, r, &req) {
		return
	}
	if _, ok := parseVersion(req.Version); !ok {
		writeError(w, http.StatusBadRequest, "invalid version")
		return
	}
	if err := s.store.SetSettings(r.Context(), map[string]string{updateSkippedKey: req.Version}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), "update.skip", "system", req.Version, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// noteClient remembers which client version a user runs and tells the client
// about the latest one.
func (s *Server) noteClient(w http.ResponseWriter, r *http.Request, userID string) {
	seen := strings.TrimSpace(r.Header.Get(clientVersionHeader))
	if _, ok := parseVersion(seen); !ok {
		seen = ""
	}
	if seen == "" && !strings.HasPrefix(r.UserAgent(), "augment.cli/") {
		return // an agent calling the HTTP API, not bce-tool
	}
	s.clientsSeen.Store(userID, clientSeen{version: seen, at: time.Now()})
	s.releaseMu.Lock()
	latest := s.clientRelease.Version
	s.releaseMu.Unlock()
	if latest != "" {
		w.Header().Set(clientLatestHeader, strings.TrimPrefix(latest, "v"))
	}
}

// clientView describes the user's client for the access token page, or is nil
// before it has connected since the server started.
func (s *Server) clientView(userID string) map[string]any {
	v, ok := s.clientsSeen.Load(userID)
	if !ok {
		return nil
	}
	seen := v.(clientSeen)
	s.releaseMu.Lock()
	latest := s.clientRelease.Version
	s.releaseMu.Unlock()
	running := cmp.Or(seen.version, lastSilentClient)
	return map[string]any{"version": seen.version, "latest": strings.TrimPrefix(latest, "v"), "outdated": newerVersion(latest, running), "seen_at": seen.at}
}
