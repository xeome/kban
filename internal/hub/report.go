package hub

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// A report is keyed by its time in Unix ms, unique across the hub.
type report struct {
	Time int64  `json:"time"`
	Text string `json:"text"`
}

// Each session keeps its newest reportMax reports, and the hub at most
// reportHub, in memory: a restart loses them, as it loses the sitting. A
// session page's event carries that session's reports, marshalled under
// h.mu, so a report's text is capped.
const (
	reportMax  = 50
	reportHub  = 500
	reportText = 64 << 10
)

func (h *hub) report(w http.ResponseWriter, r *http.Request) {
	if !jsonOnly(r) { // as ask
		http.Error(w, "Content-Type: application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct{ Session, Cwd, Text string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		http.Error(w, "body: "+err.Error(), 400)
		return
	}
	if req.Session == "" || strings.TrimSpace(req.Text) == "" {
		http.Error(w, "session and text: required", 400)
		return
	}
	if len(req.Text) > reportText {
		http.Error(w, fmt.Sprintf("text: %d KiB, more than the %d KiB a report holds", len(req.Text)>>10, reportText>>10), 400)
		return
	}
	src := where(req.Cwd)
	h.mu.Lock()
	s := h.sessions[req.Session]
	if s == nil {
		s = &session{}
		h.sessions[req.Session] = s
	}
	if s.source != nil { // an ask's source names its task, so it stays
		src.Task = s.source.Task
	}
	s.source = &src
	// The hub's newest report is never dropped, so times rise across the hub from it.
	t, held, stalest := time.Now().UnixMilli(), 0, (*session)(nil)
	for _, o := range h.sessions {
		if n := len(o.reports); n > 0 {
			held += n
			t = max(t, o.reports[n-1].Time+1)
			if o != s && (stalest == nil || o.reports[n-1].Time < stalest.reports[len(stalest.reports)-1].Time) {
				stalest = o
			}
		}
	}
	// slices.Delete clears the freed slot, so the dropped text goes.
	if len(s.reports) == reportMax {
		s.reports = slices.Delete(s.reports, 0, 1)
	} else if held >= reportHub { // s holds under 50, so others hold over 450: stalest is set
		stalest.reports = slices.Delete(stalest.reports, 0, 1)
	}
	s.reports = append(s.reports, report{t, req.Text})
	h.sessionsChangedLocked()
	h.mu.Unlock()
	io.WriteString(w, "http://"+r.Context().Value(http.LocalAddrContextKey).(net.Addr).String()+"/s/"+url.PathEscape(req.Session)) //nolint:errcheck // The report is already stored; failure to write its URL cannot undo it.
}

func firstLine(text string) string {
	for l := range strings.Lines(text) {
		l = strings.TrimSpace(l)
		if h := strings.TrimLeft(l, "#"); len(l)-len(h) <= 6 && (h == "" || h[0] == ' ' || h[0] == '\t') {
			l = strings.TrimSpace(h)
		}
		if l != "" {
			return strings.ToValidUTF8(l[:min(len(l), 200)], "") // drops a rune the cut split
		}
	}
	return ""
}
