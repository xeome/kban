package hub

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
)

type session struct {
	source  *source
	sitting []*asked
	reports []report
}

type openLine struct {
	Token    string `json:"token"`
	Session  string `json:"session"`
	Project  string `json:"project"`
	Task     string `json:"task"`
	ID       string `json:"id"`
	Question any    `json:"question"`
}

// Line goes only on a session page's stream, for its project's sessions: a
// board's stream carries no report text.
type sessionLine struct {
	Session string `json:"session"`
	Project string `json:"project"`
	Task    string `json:"task"`
	Branch  string `json:"branch"`
	Time    int64  `json:"time"`
	Line    string `json:"line,omitempty"`
}

type sittingLine struct {
	ID       string  `json:"id"`
	Question any     `json:"question"`
	Status   string  `json:"status"`
	Answer   *answer `json:"answer"`
	Relay    string  `json:"relay"`
}

type shownQuestion struct {
	Token    string          `json:"token"`
	Relay    string          `json:"relay"`
	Question json.RawMessage `json:"question"`
}

func (h *hub) sessionsEventLocked(session string) []byte {
	ev := struct {
		Open     []openLine    `json:"open"`
		Sessions []sessionLine `json:"sessions"`
		Session  any           `json:"session,omitempty"`
	}{Open: []openLine{}, Sessions: []sessionLine{}}
	var page *source
	if s := h.sessions[session]; s != nil {
		page = s.source
	}
	for _, sid := range slices.Sorted(maps.Keys(h.sessions)) {
		s := h.sessions[sid]
		for _, e := range s.sitting {
			if e.status == "open" {
				ev.Open = append(ev.Open, openLine{e.token, sid, s.source.Project, e.q["task"].(string), e.id, e.q["question"]})
			}
		}
		if s.source.Task == "" && len(s.reports) == 0 { // a report-only session whose reports were all dropped
			continue
		}
		l := sessionLine{Session: sid, Project: s.source.Project, Task: s.source.Task, Branch: s.source.Branch}
		if n := len(s.reports); n > 0 {
			l.Time = s.reports[n-1].Time
			if page != nil && s.source.Project == page.Project {
				l.Line = firstLine(s.reports[n-1].Text)
			}
		}
		ev.Sessions = append(ev.Sessions, l)
	}
	slices.SortStableFunc(ev.Sessions, func(a, b sessionLine) int { return cmp.Compare(b.Time, a.Time) })
	if session != "" {
		out := struct {
			Source    *source         `json:"source"`
			Sitting   []sittingLine   `json:"sitting"`
			Questions []shownQuestion `json:"questions"`
			Reports   []report        `json:"reports"`
		}{Sitting: []sittingLine{}, Questions: []shownQuestion{}, Reports: []report{}}
		if s := h.sessions[session]; s != nil {
			out.Source = s.source
			out.Reports = append(out.Reports, s.reports...)
			slices.Reverse(out.Reports)
			for _, e := range s.sitting {
				out.Sitting = append(out.Sitting, sittingLine{e.id, e.question, e.status, e.answer, e.relay})
				if e.status == "open" {
					out.Questions = append(out.Questions, shownQuestion{e.token, e.relay, e.raw})
				}
			}
		}
		ev.Session = out
	}
	data, _ := json.Marshal(ev)
	return data
}

func (h *hub) sessionsChangedLocked() {
	for _, bf := range h.boards {
		for s := range bf.subs {
			signal(s.sessions)
		}
	}
	for s := range h.sessionSubs {
		signal(s.sessions)
	}
}

func (h *hub) sessionEvents(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("session")
	s := &stream{make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)}
	h.mu.Lock()
	h.sessionSubs[s] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.sessionSubs, s)
		h.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	io.WriteString(w, ":\n\n") //nolint:errcheck // The stream exits on request cancellation if the client disconnects.
	signal(s.list)
	signal(s.sessions)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.list:
			data, _ := json.Marshal(h.list())
			fmt.Fprintf(w, "event: boards\ndata: %s\n\n", data) //nolint:errcheck // The stream exits on request cancellation if the client disconnects.
		case <-s.sessions:
			h.mu.Lock()
			data := h.sessionsEventLocked(session)
			h.mu.Unlock()
			fmt.Fprintf(w, "event: sessions\ndata: %s\n\n", data) //nolint:errcheck // The stream exits on request cancellation if the client disconnects.
		}
		w.(http.Flusher).Flush()
	}
}
