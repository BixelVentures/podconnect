package main

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Where a room's song comes from: the playlist or album, or Spotify's own choice after it. The engine names the
// context in its playback events only, never in /status. glLive.contextURI is the recovery code's: the last context
// an engine could load again, which outlives songs without one. What a room shows must be true now, so it is kept
// apart here and forgotten as soon as it may be another song's.

var (
	shownContextURI       = regexp.MustCompile(`^spotify:(playlist|album):[A-Za-z0-9]{22}$`)
	autoplayContextPrefix = "spotify:station:"
)

// songContext is what the engine last said about where its song comes from.
type songContext struct {
	uri   string // "" when nothing is known
	track string // the song the event named

	// From the first /status that shows the event's song: the song as /status names it (Spotify may play another
	// edition than the list's), and the login and engine that play it.
	media                string
	read                 bool
	account, incarnation string
}

// observeContextEventLocked follows every playback event; one without a context means the song has none.
func (l *glLive) observeContextEventLocked(typ string, data map[string]any) {
	switch typ {
	case "will_play", "playing", "paused", "seek":
		uri, _ := data["context_uri"].(string)
		track, _ := data["uri"].(string)
		next := songContext{uri: uri, track: track}
		if track == l.context.track {
			next.media = l.context.media
		}
		l.context = next
	case "stopped", "inactive":
		l.context = songContext{}
	default:
		return
	}
	l.contextEvents++
}

// observeContextStatusLocked takes an answered /status, read after the last event.
func (l *glLive) observeContextStatusLocked(events uint64, st glStatus) {
	if events != l.contextEvents || l.context.uri == "" {
		return
	}
	switch {
	case st.Stopped, l.context.read && !l.context.playedBy(st):
		l.context = songContext{}
	case l.context.read || st.trackURI == "":
		return
	default:
		l.context.read, l.context.media = true, st.trackURI
		l.context.account, l.context.incarnation = st.accountSHA, st.incarnation()
	}
	roomsChanged.signal()
}

func (c songContext) playedBy(st glStatus) bool {
	return c.account == st.accountSHA && c.incarnation == st.incarnation()
}

func (s glStatus) incarnation() string {
	if s.AliasBinding == nil {
		return ""
	}
	return s.AliasBinding.Incarnation
}

var queueMarkProcess = strconv.FormatInt(time.Now().UnixMilli(), 36)

// queueMark is another word every time the queue changes, whoever changed it, and "" when the engine does not say.
func (l *glLive) queueMark() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.queueChanges == 0 {
		return ""
	}
	return queueMarkProcess + "-" + strconv.FormatUint(l.queueChanges, 36)
}

// shownContext is the list the song in st comes from, or that Spotify chose it itself; neither when it is not known.
func (l *glLive) shownContext(st glStatus) (uri string, autoplay bool) {
	l.mu.Lock()
	c := l.context
	l.mu.Unlock()
	if st.trackURI == "" || st.trackURI != c.track && st.trackURI != c.media || c.read && !c.playedBy(st) {
		return "", false
	}
	if shownContextURI.MatchString(c.uri) {
		return c.uri, false
	}
	return "", strings.HasPrefix(c.uri, autoplayContextPrefix)
}
