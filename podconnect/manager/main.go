// PodConnect manager — a tiny stdlib HTTP service that powers the HA Ingress panel AND forks +
// supervises each room's (go-librespot + OwnTone) child processes.
//
// Multi-room: N HomePods, each its own (go-librespot + OwnTone) pair, added live from the panel with
// no add-on restart. The set of rooms is persisted to /data/rooms.json (room 0 migrated from the
// legacy single-room setup, keeping its creds/identity/library). The manager renders each room's
// configs, spawns + supervises its children (replacing the s6 services go-librespot/owntone/
// gl-watchdog/select-homepod), runs the volume/transport bridge, and serves the picker UI.
//
// No third-party deps on purpose. Keep it boring and dependency-free.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// log is the package-wide logger (aliased so the other files can call log.Printf without each
// importing "log"). Same behavior as the stdlib default logger.
var log = stdlog.Default()

var (
	dataDir = envOr("DATA_DIR", "/data")
	port    = envOr("PORT", "8099")
)

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

type device struct {
	ID                string                   `json:"id"`
	Name              string                   `json:"name"`
	Selected          bool                     `json:"selected"`
	NeedsAuth         bool                     `json:"needs_auth"`
	AttentionIdentity *nativeAttentionIdentity `json:"attention_identity,omitempty"`

	// OwnTone 29.2 also lists RAOP as "AirPlay 1". Only AirPlay 2 is a bound room output.
	airplay2 bool
	// volume is the output's own level (0..100) as OwnTone reports it, valid
	// when hasVolume. Unexported: it is not part of the /api/state device shape.
	volume    int
	hasVolume bool
	// emission is OwnTone's own answer whether the player's PCM reaches this
	// output's current session now: "open", or why not ("none", "starting",
	// "failed", "gated", "unowned"). "" when this OwnTone does not report it.
	emission string
	// emitted counts RTP packets OwnTone sent to this output's session (-1 = not reported).
	emitted int64
}

type stateResp struct {
	Speaker    string   `json:"speaker"`
	Saved      string   `json:"saved"`
	OwntoneUp  bool     `json:"owntone_up"`
	Devices    []device `json:"devices"`
	Playing    bool     `json:"playing"`
	Released   bool     `json:"released"`
	NowPlaying string   `json:"now_playing"`
	Volume     int      `json:"volume"` // 0..100, or -1 if unknown
	// The watchdog's last engine reset in the past 10 minutes: "resumed" the
	// same playback, or "stopped" when it could not (absent otherwise).
	Recovery *roomRecovery `json:"recovery,omitempty"`
	// SoundFault names why the playing room is not heard right now (the
	// watchdog's current violation, e.g. "output_silent"); absent when fine.
	// "playing" stays the engine's state; this says whether it is audible.
	SoundFault string     `json:"sound_fault,omitempty"`
	Heal       *healStats `json:"heal,omitempty"`
	// The desired-state reconciler's counters (shadow mode: it never sends).
	Reconcile *reconcileCounters `json:"reconcile,omitempty"`
}

func selectionPath() string { return filepath.Join(dataDir, "selected_output.json") }

func readSaved() string {
	b, err := os.ReadFile(selectionPath())
	if err != nil {
		return ""
	}
	var s struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(b, &s)
	return s.Name
}

func writeSaved(name string) error {
	b, _ := json.Marshal(map[string]string{"name": name})
	return os.WriteFile(selectionPath(), b, 0o644)
}

// readSpeaker returns the speaker's effective display name: the explicit speaker_name option, or —
// in auto-name mode (option empty) — the picked HomePod's name. This is what the Connect device and
// the HA entity end up called.
func readSpeaker() string {
	if s := speakerNameOpt(); s != "" {
		return s
	}
	return readSaved()
}

// speakerNameOpt is the raw speaker_name option ("" => auto-name mode).
func speakerNameOpt() string {
	b, err := os.ReadFile(filepath.Join(dataDir, "options.json"))
	if err != nil {
		return ""
	}
	var o struct {
		SpeakerName string `json:"speaker_name"`
	}
	_ = json.Unmarshal(b, &o)
	return strings.TrimSpace(o.SpeakerName)
}

const defaultGraceMinutes = 3 // grace-release default if the option is unset

// readGraceMinutes is the configurable grace-release period (minutes) before an idle HomePod is
// freed for other apps. Defaults to 3; 0 = release as soon as playback stops.
func readGraceMinutes() int {
	b, err := os.ReadFile(filepath.Join(dataDir, "options.json"))
	if err != nil {
		return defaultGraceMinutes
	}
	var o struct {
		GraceMinutes *json.Number `json:"grace_minutes"`
	}
	if json.Unmarshal(b, &o) != nil || o.GraceMinutes == nil {
		return defaultGraceMinutes
	}
	n, err := o.GraceMinutes.Int64()
	if err != nil || n < 0 {
		return defaultGraceMinutes
	}
	return int(n)
}

const defaultBufferMs = 500 // OwnTone start_buffer_ms default (vs OwnTone's own 2250 ms)

// readBufferMs is the configurable OwnTone start_buffer_ms — the output pre-buffer before playback
// starts. LOWER = snappier track skips but more "Source is not providing sufficient data" underruns
// (audio dropouts) on weak networks; HIGHER = rock-solid but a touch more skip lag. Note: the bulk of
// the ~2 s HomePod skip latency is AirPlay 2's inherent sync buffer and is NOT removable here. Clamped
// to [50, 2000]; defaults to 500.
func readBufferMs() int {
	b, err := os.ReadFile(filepath.Join(dataDir, "options.json"))
	if err != nil {
		return defaultBufferMs
	}
	var o struct {
		BufferMs *json.Number `json:"buffer_ms"`
	}
	if json.Unmarshal(b, &o) != nil || o.BufferMs == nil {
		return defaultBufferMs
	}
	n, err := o.BufferMs.Int64()
	if err != nil || n < 50 {
		return defaultBufferMs
	}
	if n > 2000 {
		n = 2000
	}
	return int(n)
}

func readHomepodName() string {
	b, err := os.ReadFile(filepath.Join(dataDir, "options.json"))
	if err != nil {
		return ""
	}
	var o struct {
		HomepodName string `json:"homepod_name"`
	}
	_ = json.Unmarshal(b, &o)
	return o.HomepodName
}

// readAttentionToken is the optional shared secret guarding the Attention API. Empty ("" option, the
// default) leaves /api/attention open — fine on a trusted LAN. When set, requests must carry it in
// the X-PodConnect-Token header (the duck primitive is the one endpoint built for EXTERNAL control).
func readAttentionToken() string {
	b, err := os.ReadFile(filepath.Join(dataDir, "options.json"))
	if err != nil {
		return ""
	}
	var o struct {
		AttentionToken string `json:"attention_token"`
	}
	_ = json.Unmarshal(b, &o)
	return strings.TrimSpace(o.AttentionToken)
}

// fetchOutputsFrom returns the AirPlay outputs a given OwnTone instance has discovered, and whether
// it answered. Parsed defensively (map + UseNumber) so a field OwnTone serializes as a number rather
// than a string — notably the 64-bit output "id" — can't make a strict decoder drop every device.
func fetchOutputsFrom(base string) ([]device, bool) {
	return fetchOutputsContext(context.Background(), base)
}

func fetchOutputsContext(ctx context.Context, base string) ([]device, bool) {
	cl := &http.Client{Timeout: 4 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/outputs", nil)
	if err != nil {
		return nil, false
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	var raw struct {
		Outputs []map[string]any `json:"outputs"`
	}
	if err := dec.Decode(&raw); err != nil || raw.Outputs == nil || dec.Decode(new(any)) != io.EOF {
		return nil, false
	}
	out := []device{}
	for _, o := range raw.Outputs {
		typ, _ := o["type"].(string)
		// OwnTone reports HomePods as "AirPlay 2" (not "AirPlay"), so match the prefix — an exact
		// "airplay" compare silently dropped every device and left the picker empty.
		if !strings.HasPrefix(strings.ToLower(typ), "airplay") {
			continue
		}
		name, _ := o["name"].(string)
		var native *nativeAttentionIdentity
		if encoded, err := json.Marshal(o["attention_identity"]); err == nil {
			var decoded nativeAttentionIdentity
			if json.Unmarshal(encoded, &decoded) == nil && decoded.valid() && decoded.DeviceID == fmt.Sprint(o["id"]) {
				native = &decoded
			}
		}
		volume, hasVolume := 0, false
		if n, ok := o["volume"].(json.Number); ok {
			if v, err := n.Int64(); err == nil && v >= 0 && v <= 100 {
				volume, hasVolume = int(v), true
			}
		}
		out = append(out, device{
			ID:                fmt.Sprint(o["id"]), // works whether id is a JSON string or number
			Name:              name,
			airplay2:          strings.EqualFold(typ, "AirPlay 2"),
			Selected:          asBool(o["selected"]),
			NeedsAuth:         asBool(o["needs_auth_key"]) || asBool(o["requires_auth"]),
			AttentionIdentity: native,
			volume:            volume,
			hasVolume:         hasVolume,
			emission:          outputEmission(o["emission"]),
			emitted:           outputEmitted(o["emitted_packets"]),
		})
	}
	return out, true
}

func asBool(v any) bool { b, _ := v.(bool); return b }

// outputEmitted reads OwnTone's emitted packet counter (-1 = not reported).
func outputEmitted(v any) int64 {
	switch n := v.(type) {
	case float64:
		if n >= 0 {
			return int64(n)
		}
	case json.Number:
		if i, err := n.Int64(); err == nil && i >= 0 {
			return i
		}
	}
	return -1
}

// outputEmission keeps only the closed set of emission words OwnTone reports.
func outputEmission(v any) string {
	s, _ := v.(string)
	switch s {
	case "open", "none", "starting", "failed", "gated", "unowned", "route_lost":
		return s
	}
	return ""
}

// selectOnOwntoneAt activates exactly one output on a given OwnTone (the proven call select-homepod
// uses).
func selectOnOwntoneAt(base, id string) bool {
	cl := &http.Client{Timeout: 4 * time.Second}
	req, _ := http.NewRequest(http.MethodPut, base+"/api/outputs/set", bytes.NewBufferString(`{"outputs":["`+id+`"]}`))
	resp, err := cl.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func clampPct(p int) int {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// owntoneOutputVolume returns the volume (0-100) and id of the room's active HomePod — the first
// SELECTED AirPlay output. ok=false when none is selected. Reading/writing the specific output
// (not OwnTone's master) is what makes the sync deterministic on multi-output setups.
func owntoneOutputVolume(base string) (vol int, id string, ok bool) {
	return owntoneOutputVolumeForIntent(base, nil)
}

func owntoneOutputVolumeForIntent(base string, live *glLive) (vol int, id string, ok bool) {
	var nativeRequest *nativeManualObservation
	if live != nil {
		nativeRequest = live.nativeCatalogRequest()
	}
	cl := &http.Client{Timeout: 3 * time.Second}
	resp, err := cl.Get(base + "/api/outputs")
	if err != nil {
		return 0, "", false
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	var raw struct {
		Outputs []map[string]any `json:"outputs"`
	}
	if err := dec.Decode(&raw); err != nil {
		return 0, "", false
	}
	if live != nil {
		live.observeNativeCatalog(raw.Outputs, nativeRequest)
	}
	for _, o := range raw.Outputs {
		typ, _ := o["type"].(string)
		if !strings.HasPrefix(strings.ToLower(typ), "airplay") {
			continue
		}
		if sel, _ := o["selected"].(bool); !sel {
			continue
		}
		v := 0
		if n, ok2 := o["volume"].(json.Number); ok2 {
			f, _ := n.Float64()
			v = int(f)
		}
		return clampPct(v), fmt.Sprint(o["id"]), true
	}
	return 0, "", false
}

// setOwntoneOutputVolume sets one specific HomePod output's volume (0-100).
func setOwntoneOutputVolume(base, id string, pct int) {
	cl := &http.Client{Timeout: 3 * time.Second}
	req, _ := http.NewRequest(http.MethodPut,
		fmt.Sprintf("%s/api/player/volume?volume=%d&output_id=%s", base, clampPct(pct), id), nil)
	if resp, err := cl.Do(req); err == nil {
		resp.Body.Close()
	}
}

// glStatus is the slice of go-librespot's /status the bridge needs.
type glStatus struct {
	Active       bool // a Spotify session is present (status returned data)
	volumeSteps  float64
	HasVol       bool
	VolPct       int // 0-100
	Paused       bool
	Stopped      bool
	SelAlias     int           // device-aliases: currently selected alias id (0 = none), from the fork's /status
	AliasBinding *aliasBinding // nil preserves the old engine protocol; nonnil must be current
	trackURI     string        // private item anchor for revision hints
	positionMS   int64         // where in that item, at this read
	accountSHA   string        // sha256 of the engine's logged-in canonical username, "" if unread
}

// librespotStatus reads go-librespot's /status once (volume + transport). With external_volume:true
// go-librespot reports the volume (0..volume_steps) instead of scaling the PCM. Active=false when
// there's no session (idle /status is empty).
func librespotStatus(base string) glStatus {
	st, _ := librespotStatusContext(context.Background(), base)
	return st
}
func librespotStatusContext(ctx context.Context, base string) (glStatus, bool) {
	st, _, ok := librespotSnapshot(ctx, base)
	return st, ok
}

// A decoder start can block /status. Keep metadata from the very same read
// as the account and transport, without retaining it in the shared glStatus.
func librespotSnapshot(ctx context.Context, base string) (glStatus, json.RawMessage, bool) {
	cl := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/status", nil)
	if err != nil {
		return glStatus{}, nil, false
	}
	resp, err := cl.Do(req)
	if err != nil {
		return glStatus{}, nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return glStatus{}, nil, true
	}
	if resp.StatusCode != http.StatusOK {
		return glStatus{}, nil, false
	}
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	var st struct {
		Username      string          `json:"username"`
		Volume        *json.Number    `json:"volume"`
		VolumeSteps   *json.Number    `json:"volume_steps"`
		Paused        bool            `json:"paused"`
		Stopped       bool            `json:"stopped"`
		SelectedAlias *json.Number    `json:"selected_alias_id"`
		AliasBinding  *aliasBinding   `json:"alias_binding"`
		Track         json.RawMessage `json:"track"`
	}
	if err := dec.Decode(&st); err != nil || dec.Decode(new(any)) != io.EOF {
		return glStatus{}, nil, false // only an explicit 204 proves no session
	}
	out := glStatus{Active: st.Username != "" || st.Volume != nil, Paused: st.Paused, Stopped: st.Stopped, AliasBinding: st.AliasBinding}
	out.accountSHA = canonicalUsernameDigest(st.Username)
	var track struct {
		URI      string `json:"uri"`
		Position int64  `json:"position"`
	}
	if json.Unmarshal(st.Track, &track) == nil {
		out.trackURI, out.positionMS = track.URI, track.Position
	}
	if st.SelectedAlias != nil {
		if n, e := st.SelectedAlias.Int64(); e == nil {
			out.SelAlias = int(n)
		}
	}
	if st.VolumeSteps != nil {
		out.volumeSteps, _ = st.VolumeSteps.Float64()
	}
	if st.Volume != nil && st.VolumeSteps != nil {
		v, _ := st.Volume.Float64()
		m := out.volumeSteps
		if m > 0 {
			out.VolPct, out.HasVol = clampPct(int(math.Round(v/m*100))), true
		}
	}
	return out, st.Track, out.Active || out.Stopped
}

// setLibrespotVolumePct best-effort sets go-librespot's volume from a percent (it reports
// volume_steps as the max). Used by the test so the gentle level holds even if a session is active
// and the syncer would otherwise mirror a louder level.
func setLibrespotVolumePct(base string, pct int) {
	setLibrespotVolumePctOrigin(base, pct, false)
}
func setLibrespotVolumePctOwned(base string, pct int) {
	setLibrespotVolumePctOrigin(base, pct, true)
}
func setLibrespotVolumePctOrigin(base string, pct int, owned bool) {
	_ = postVolume(context.Background(), base, pct, librespotStatus(base).volumeSteps, owned)
}
func postVolume(ctx context.Context, base string, pct int, max float64, owned bool) error {
	if max <= 0 || math.IsInf(max, 0) || math.IsNaN(max) {
		return errors.New("invalid engine volume steps")
	}
	raw := int(math.Round(float64(clampPct(pct)) / 100 * max))
	body := map[string]any{"volume": raw}
	if owned {
		process, id := attentionManagerProcess(), attentionUUID()
		if process == "" || id == "" {
			return errors.New("missing manager volume identity")
		}
		body["manager_process"] = process
		body["request_id"] = id
	}
	return librespotPostJSONContext(ctx, base, "/player/volume", body)
}

// owntonePlayerState returns OwnTone's player state ("play"/"pause"/"stop"), or "" on error.
func owntonePlayerState(base string) string {
	cl := &http.Client{Timeout: 3 * time.Second}
	resp, err := cl.Get(base + "/api/player")
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var p struct {
		State string `json:"state"`
	}
	if json.NewDecoder(resp.Body).Decode(&p) != nil {
		return ""
	}
	return p.State
}

// owntoneTransport issues a player transport command ("play" or "pause"). A plain
// pause while a Native owner holds the output transport answers 204: the room is
// already paused by its owner (plain-pause-idempotent-owntone.patch).
func owntoneTransport(base, action string) error {
	cl := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequest(http.MethodPut, base+"/api/player/"+action, nil)
	if err != nil {
		return err
	}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("owntone %s returned HTTP %d", action, resp.StatusCode)
	}
	return nil
}

var errPlayerNoSession = errors.New("go-librespot returned HTTP 204 (no session)")

// librespotTransport issues a go-librespot transport command ("pause" or "resume").
func librespotTransport(base, action string) error {
	return librespotTransportContext(context.Background(), base, action)
}

func librespotTransportContext(ctx context.Context, base, action string) error {
	cl := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/player/"+action, nil)
	if err != nil {
		return err
	}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// The pinned engine uses 204 for ErrNoSession; accepted commands return 200.
	if resp.StatusCode == http.StatusNoContent {
		return errPlayerNoSession
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("go-librespot %s returned HTTP %d", action, resp.StatusCode)
	}
	return nil
}

// transportRooms reports backend acceptance, not physical playback proof. A failed
// command is never retried: its side effect may already have reached the player.
func transportRooms(w http.ResponseWriter, rooms []*Room, action string) {
	if len(rooms) == 0 {
		http.Error(w, "no matching speaker", http.StatusNotFound)
		return
	}
	failed := make([]string, 0)
	for _, rm := range rooms {
		var err error
		if action == "resume" {
			// The one engine resumes only in the addressed room, on its HomePod alone.
			primary := primaryRoom()
			if primary == nil {
				err = errRoomOutput
			} else {
				err = playInRoom(primary, rm, func() error { return librespotTransport(primary.Librespot, "resume") })
			}
		} else {
			err = librespotTransport(rm.Librespot, action)
		}
		if action == "pause" {
			// Silence AirPlay even if Spotify is unavailable; either failure matters.
			if airplayErr := owntoneTransport(rm.OwnTone, "pause"); airplayErr != nil {
				log.Printf("rooms[%s]: AirPlay pause failed: %v", rm.ID, airplayErr)
				if err == nil {
					err = airplayErr
				}
			} else if err == nil {
				if rm.Idx == 0 {
					spotifyPause.observe(true, time.Now())
				}
				stopOwnToneAfterPause(rm.OwnTone) // R2: stopped, never suspended on the pipe
			}
		}
		if err != nil {
			log.Printf("rooms[%s]: %s failed: %v", rm.ID, action, err)
			failed = append(failed, rm.ID)
		}
	}
	if len(failed) > 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		writeJSON(w, map[string]any{"ok": false, "failed_rooms": failed})
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func glConfigPath(r *Room) string { return filepath.Join(r.ConfigDir, "config.yml") }

// setGLDeviceName rewrites the device_name line in a room's go-librespot config.yml. Returns true if
// it actually changed (so the caller only restarts when needed). The device_id is persisted
// separately, so renaming never spawns a ghost Connect device.
func setGLDeviceName(r *Room, name string) bool {
	p := glConfigPath(r)
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	want := `device_name: "` + name + `"`
	lines := strings.Split(string(b), "\n")
	for i, ln := range lines {
		if strings.HasPrefix(strings.TrimSpace(ln), "device_name:") {
			if strings.TrimSpace(ln) == want {
				return false
			}
			lines[i] = want
			return os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644) == nil
		}
	}
	return false
}

// roomTrack is the Spotify item a room plays, for players that show artwork and a timeline.
type roomTrack struct {
	URI        string   `json:"uri"`
	Title      string   `json:"title"`
	Artists    []string `json:"artists"`
	Album      string   `json:"album"`
	ArtworkURL string   `json:"artwork_url,omitempty"`
	PositionMS int64    `json:"position_ms"`
	DurationMS int      `json:"duration_ms"`
}

func currentTrack(raw json.RawMessage) *roomTrack {
	var track struct {
		URI         string   `json:"uri"`
		Name        string   `json:"name"`
		ArtistNames []string `json:"artist_names"`
		AlbumName   string   `json:"album_name"`
		AlbumCover  string   `json:"album_cover_url"`
		Position    int64    `json:"position"`
		Duration    int      `json:"duration"`
	}
	if json.Unmarshal(raw, &track) != nil || track.Name == "" {
		return nil
	}
	if track.ArtistNames == nil {
		track.ArtistNames = []string{}
	}
	return &roomTrack{URI: track.URI, Title: track.Name, Artists: track.ArtistNames,
		Album: track.AlbumName, ArtworkURL: track.AlbumCover, PositionMS: track.Position, DurationMS: track.Duration}
}

func (t *roomTrack) nowPlaying() string {
	if t == nil {
		return ""
	}
	if len(t.Artists) > 0 && t.Artists[0] != "" {
		return t.Artists[0] + " — " + t.Title
	}
	return t.Title
}

const volTol = 2 // ±%, absorbs 0-100 <-> 0-volume_steps rounding so our own writes aren't seen as input

// decideVolume is the pure bidirectional volume reconcile (no I/O -> unit-tested). One canonical
// percent: whichever side drifted from canon beyond the tolerance becomes the new canon (Spotify
// wins ties), then canon is pushed to any side that still differs. Comparing to canon with a
// tolerance is what prevents echo/ping-pong between the two writes.
func decideVolume(canon, gl int, glOk bool, ot int, otOk bool) (newCanon int, setGl, setOt bool) {
	if !glOk && !otOk {
		return canon, false, false
	}
	if canon < 0 {
		if glOk {
			canon = gl
		} else {
			canon = ot
		}
	} else {
		glCh := glOk && abs(gl-canon) > volTol
		otCh := otOk && abs(ot-canon) > volTol
		switch {
		case glCh: // Spotify wins ties
			canon = gl
		case otCh: // HomePod button moved it
			canon = ot
		}
	}
	setGl = glOk && abs(gl-canon) > volTol
	setOt = otOk && abs(ot-canon) > volTol
	return canon, setGl, setOt
}

// b maps a bool to 1/0 — the canonical play(1)/pause(0) encoding the transport reconcile works in.
func b(p bool) int {
	if p {
		return 1
	}
	return 0
}

// transState tracks play/pause sync with awareness of OwnTone's startup lag. OwnTone reaches "play"
// ~1-2s after a command (buffering), so its state can't be trusted for the back-direction until it
// has CONFIRMED our last command — otherwise the lag reads as a HomePod pause (the flicker), and a
// blanket time delay would also stall rapid toggling. So: forward (Spotify->OwnTone) always runs;
// back (HomePod->Spotify) only fires once OwnTone has confirmed our command, so a genuine top-tap (a
// divergence AFTER confirmation) is caught but startup lag is not. Rapid play/pause works because the
// forward path is never delayed.
type transState struct {
	canon       int  // -1 unknown, 0 paused, 1 playing
	otTarget    int  // -1 none, else the last state we commanded OwnTone
	otConfirmed bool // has OwnTone reached otTarget since we set it
}

// decide consumes one tick's readings and returns the state to command each side (-1 = no command).
func (ts *transState) decide(glPlaying, otPlaying, otValid bool) (setGl, setOt int) {
	gp, op := b(glPlaying), b(otPlaying)
	if ts.canon < 0 {
		ts.canon = gp
	}
	if otValid && ts.otTarget >= 0 && op == ts.otTarget {
		ts.otConfirmed = true
	}
	switch {
	case gp != ts.canon: // Spotify changed -> wins
		ts.canon = gp
	case otValid && ts.otConfirmed && op != ts.canon: // genuine HomePod tap (post-confirmation divergence)
		ts.canon = op
	}
	setGl, setOt = -1, -1
	if gp != ts.canon {
		setGl = ts.canon
	}
	if otValid && op != ts.canon {
		setOt = ts.canon
		if ts.otTarget != ts.canon {
			ts.otTarget, ts.otConfirmed = ts.canon, false
		}
	}
	return
}

// The rendered engine configuration and the native bridge share one start policy.
// A fresh session begins here; later same-session user volume remains theirs.
const startVolumePercent = 35

const initialVolumeCap = startVolumePercent // compatibility with existing bridge tests

func playWord(c int) string {
	if c == 1 {
		return "play"
	}
	return "pause"
}

// legacyReleasedPath is the single-room flag the migration reads to seed room 0's Released field.
func legacyReleasedPath() string { return filepath.Join(dataDir, "released") }

// releasedPath is a room's per-room release flag at /data/rooms/<id>/released. The bridge honors it
// so a freed HomePod isn't re-grabbed until Spotify resumes.
func releasedPath(r *Room) string { return filepath.Join(dataDir, "rooms", r.ID, "released") }

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// routeAliasOutput is the device-aliases router: when the user picks alias N in Spotify's Connect
// menu, point the (single, primary) OwnTone at room N's HomePod so the audio follows the choice. Alias
// ids are 1-based and indexed into connectAliases() order (= the room list order). Returns whether it
// successfully selected an output. Best-effort; matches the HomePod by id then name.
func routeAliasOutput(primaryOwnTone string, aliasId int) bool {
	accepted, _ := routeAliasOutputForIntent(primaryOwnTone, aliasId, nil, 0)
	return accepted
}

// routeIntentCurrent checks completion currency only. Dispatch authority is the
// recorded mutex-owned admitRoute claim below, not this observation.
func routeIntentCurrent(live *glLive, aliasId int, revision uint64) bool {
	if live == nil {
		return true // compatibility for the standalone selector's existing tests
	}
	status, currentRevision := live.routeSnapshot()
	return status.SelAlias == aliasId && currentRevision == revision
}

// One serial bridge owns the admitted command. A later intent cannot unsend an
// admitted PUT, but its completion cannot publish obsolete bridge bookkeeping.
// Returns desired-selection acceptance and whether this intent is still current.
func routeAliasOutputForIntent(primaryOwnTone string, aliasId int, live *glLive, revision uint64) (bool, bool) {
	return routeAliasOutputForAttentionIntent(primaryOwnTone, aliasId, live, revision, nil)
}

func routeAliasOutputForAttentionIntent(primaryOwnTone string, aliasId int, live *glLive, revision uint64, att *attention, protectStart ...bool) (bool, bool) {
	return routeAliasOutputWithGuard(primaryOwnTone, aliasId, live, revision, att, nil, protectStart...)
}

func routeAliasOutputWithGuard(primaryOwnTone string, aliasId int, live *glLive, revision uint64, att *attention, guard func() bool, protectStart ...bool) (bool, bool) {
	return routeAliasOutputWithGuardOutcome(primaryOwnTone, aliasId, live, revision, att, guard, nil, protectStart...)
}

func routeAliasOutputWithGuardOutcome(primaryOwnTone string, aliasId int, live *glLive, revision uint64, att *attention, guard func() bool, primeOutcome *startPrimeOutcome, protectStart ...bool) (bool, bool) {
	recovery := len(protectStart) > 1 && protectStart[1]
	diagnostic := func(reason string) {
		if recovery {
			log.Printf("connect-recovery route reason=%s", reason)
		}
	}
	current := func() bool { return (guard == nil || guard()) && routeIntentCurrent(live, aliasId, revision) }
	if !current() {
		diagnostic("initial_stale")
		return false, false
	}
	diagnostic("entered")
	rooms := loadRooms()
	var binding *aliasBinding
	if live != nil {
		status, currentRevision := live.routeSnapshot()
		if status.SelAlias != aliasId || currentRevision != revision {
			diagnostic("snapshot_stale")
			return false, false
		}
		binding = status.AliasBinding
	}
	var target *Room
	if binding != nil {
		if !binding.valid() {
			diagnostic("binding_invalid")
			return false, false
		}
		for _, room := range rooms {
			if room.ID == binding.RoomID {
				target = room
				break
			}
		}
		if target == nil {
			diagnostic("bound_room_missing")
			return false, false
		}
	} else {
		if aliasId < 1 || aliasId > len(rooms) {
			diagnostic("alias_out_of_range")
			return false, current()
		}
		target = rooms[aliasId-1]
	}
	// Spotify is about to take this speaker: radio there stops first, so the
	// HomePod has one sender (last command wins).
	radioOwner.yield(context.Background(), target.ID)
	var nativeRequest *nativeManualObservation
	if live != nil {
		nativeRequest = live.nativeCatalogRequest()
	}
	devs, ok := fetchOutputsFrom(primaryOwnTone)
	if !ok || len(devs) == 0 {
		diagnostic("outputs_unavailable")
		return false, current()
	}
	if live != nil {
		live.observeNativeDevices(devs, nativeRequest)
	}
	idx, _ := matchOutput(devs, target.HomepodID, target.HomepodName)
	if idx < 0 {
		diagnostic("output_not_found")
		have := make([]string, 0, len(devs))
		for _, d := range devs {
			have = append(have, d.Name)
		}
		log.Printf("alias-route: alias %d (%s) — HomePod %q not on primary OwnTone; available: %v", aliasId, target.Name, target.HomepodName, have)
		return false, current()
	}
	var admitNative func() bool
	if live != nil {
		admitNative = func() bool {
			return admitRoomAliasRoute(target, binding, live, aliasId, revision)
		}
	}
	if len(protectStart) > 0 && protectStart[0] {
		// The bridge is the audible route owner. Prime the *saved exact output*
		// before native attention or selection; pipe_autostart can start at selection.
		if target.HomepodID == "" || devs[idx].ID != target.HomepodID || !current() {
			diagnostic("prime_rejected_or_stale")
			return false, current()
		}
		outcome := primeConfiguredStartVolumeOutcome(primaryOwnTone, target.HomepodID, false, recovery)
		if primeOutcome != nil {
			*primeOutcome = outcome
		}
		if outcome != startPrimeAccepted {
			diagnostic("prime_rejected_or_stale")
			return false, current()
		}
	}
	diagnostic("prime_completed")
	// Only a conversation in the target room ducks the speaker it moves to.
	if att != nil {
		att = attentionForTarget(target, att)
	}
	if att != nil && !att.nativeTargetForRoute(primaryOwnTone, devs[idx].ID, admitNative) {
		return false, current()
	}
	cl := &http.Client{Timeout: 4 * time.Second}
	selectionURL := primaryOwnTone + "/api/outputs/set"
	if recovery {
		selectionURL += "?recovery=connect"
	}
	req, err := http.NewRequest(http.MethodPut, selectionURL, bytes.NewBufferString(`{"outputs":["`+devs[idx].ID+`"]}`))
	if err != nil {
		return false, current()
	}
	// The claim is command admission, not HTTP sent/native ACK. Never hold the
	// live mutex across network I/O. No catalog or other work follows admission.
	if !current() {
		diagnostic("pre_send_stale")
		return false, false
	}
	if live != nil && !admitRoomAliasRoute(target, binding, live, aliasId, revision) {
		diagnostic("alias_admission_rejected")
		return false, false
	}
	diagnostic("selection_sent")
	resp, err := cl.Do(req)
	if err != nil {
		diagnostic("selection_transport_error")
		return false, current()
	}
	defer resp.Body.Close()
	if !current() {
		diagnostic("post_response_stale")
		return false, false
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		diagnostic("selection_http_rejected")
		log.Printf("alias-route: alias %d output selection failed; recovery remains pending", aliasId)
		reconcileDid(target.ID, "select_output", playerSpotify, devs[idx].ID, "bridge", false)
		return false, true
	}
	if len(protectStart) > 0 && protectStart[0] {
		attentionActive := att != nil && att.snapshot(time.Now()).Active
		if attentionActive {
			volume, selected := selectedStartOutput(primaryOwnTone, target.HomepodID)
			if !selected || volume > startLevelForOutput(target.HomepodID) {
				return false, current()
			}
		} else if !checkedStartVolume(primaryOwnTone, target.HomepodID, recovery) {
			diagnostic("post_volume_failed")
			return false, current()
		}
		if !current() {
			diagnostic("post_volume_stale")
			return false, false
		}
	}
	log.Printf("alias-route: alias %d -> room %q -> HomePod %q", aliasId, target.Name, devs[idx].Name)
	reconcileDid(target.ID, "select_output", playerSpotify, devs[idx].ID, "bridge", true)
	return true, true
}

// roomBridge keeps one room's HomePod and go-librespot in step, BIDIRECTIONALLY:
//
//   - Volume (decideVolume): Spotify/HA slider <-> HomePod hardware buttons. external_volume:true means
//     loudness lives in OwnTone's AirPlay output; the reconcile keeps that output and go-librespot's
//     reported volume on ONE canonical value (tolerance prevents echo), so turning the HomePod down
//     physically moves Spotify/HA and vice-versa. ONE edge-safe never-loud guard caps a brand-new
//     session's first volume (initialVolumeCap) so a remembered 100% can't blast; your own resume is
//     not re-capped. (The 0.16-0.17 held-window cap caused oscillation and was removed in 0.20-0.21;
//     this reconcile itself is stable.)
//   - Transport (transState): a Spotify pause pauses the HomePod instantly, and a HomePod top-tap
//     pauses/resumes Spotify (best-effort). Startup-aware so it never flickers or stalls rapid taps.
//
// Skipped while THIS room's test tone plays, and while a duck holds the room. Per-room.
func roomBridge(room *Room, tone *boolFlag, live *glLive, att *attention) {
	volCanon := -1    // canonical volume % for the bidirectional reconcile (-1 = re-seed from live)
	lastPlayVol := -1 // last canonical volume while actually PLAYING — distinguishes your own
	// pause/resume (same level) from a transfer that brings a remembered/loud one
	var lastAliasBinding *aliasBinding
	lastAlias := 0             // device-aliases: last alias id we routed output for (0 = none yet)
	aliasRoutePending := false // a route attempt failed; retry on the throttle (not every tick)
	aliasRetryAt := time.Now()
	trans := transState{canon: -1, otTarget: -1}
	var transIntent glTransportIntent
	prevActive := false      // edge-detect a NEW session (inactive->active) for the one-shot never-loud cap
	prevPlaying := false     // edge-detect Spotify starting to play (suspended-OwnTone resume)
	capped := false          // this session's fresh-cap already handled (volume settled <= ceiling)
	prearmNext := time.Now() // throttle for the idle "hold the HomePod output low" safety guard
	for {
		owners := []roomAttention{}
		custodySettled := true
		for _, owner := range roomAttentions(room, att) {
			if owner.att.reconcileCustody() {
				owners = append(owners, owner)
			} else if route := spotifyRouteRoomID(live.Get(), loadRooms()); owner.roomID == room.ID ||
				route == "" || route == owner.roomID {
				custodySettled = false
			} // else a HomePod that is gone holds only its own room; its journal is tried again next tick
		}
		if !custodySettled {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		if !tone.Load() {
			// Wave 3: read the room's live state in-memory (pushed by runGLEvents from the /events
			// websocket, seeded + falling back to /status polling) instead of hitting /status each tick.
			// The 200ms cadence + volume-cap guards below are unchanged — this is now a cheap memory read.
			gl, intent := live.transportSnapshot()
			aliasRevision := intent.aliasRevision
			// Route release protects a shared HomePod from new claims, but it
			// cannot strand an original voice duck's native cleanup custody.
			// Only the attention owner may retire its already-admitted lease;
			// this path never selects, primes, or reclaims the released output.
			if room.Idx == 0 && fileExists(releasedPath(room)) {
				for _, owner := range owners {
					owner.att.settleInactiveOriginal(room.OwnTone)
				}
			}
			if room.Idx == 0 && gl.AliasBinding != nil && !gl.AliasBinding.valid() {
				for _, owner := range owners {
					owner.att.expire(time.Now()) // retain pending restore until output identity is known
				}
				time.Sleep(200 * time.Millisecond)
				continue // unknown bound selection cannot reclaim a positional primary
			}
			if handled, completed := tryExplicitConnectRecoveryOutcome(room, live, att); handled {
				// Seed history from the exact successful route receipt, not a
				// possibly older snapshot or a new event after its completion.
				if completed != nil {
					lastAlias = completed.alias
					lastAliasBinding = copyAliasBinding(completed.binding)
					aliasRoutePending = false
					capped = completed.startOwned
					volCanon = -1
					if completed.startOwned {
						volCanon = startVolumePercent
						if completed.binding != nil {
							volCanon = startLevelForRoom(completed.binding.RoomID)
						}
					}
				}
				prevActive = gl.Active
				if completed != nil {
					prevActive = true
				}
				time.Sleep(200 * time.Millisecond)
				continue
			}
			if holdReleasedBridgeRoute(room, gl, intent) {
				prevActive = gl.Active
				time.Sleep(200 * time.Millisecond)
				continue
			}
			aliasRoutedThisTick := false

			// Device-aliases routing: when the primary engine reports a newly-selected alias, point THIS
			// (single) OwnTone at the matching room's HomePod so audio follows the Spotify menu choice.
			// Only the primary room runs in alias mode (single-engine), so this is the one router.
			// Attempt on change; on failure retry on a 3s throttle (NOT every tick — that flooded the log
			// + hammered OwnTone when the target HomePod was momentarily missing).
			// A bound Native alias is observation, never an ordinary route grant.
			boundNativeRoute := room.Idx == 0 && gl.AliasBinding != nil && gl.AliasBinding.valid()
			if room.Idx == 0 && gl.SelAlias > 0 && !boundNativeRoute {
				if aliasRouteChanged(gl.SelAlias, lastAlias, gl.AliasBinding, lastAliasBinding) || (aliasRoutePending && time.Now().After(aliasRetryAt)) {
					accepted, current := routeAliasOutputForAttentionIntent(room.OwnTone, gl.SelAlias, live, aliasRevision, att, true)
					if !current {
						time.Sleep(200 * time.Millisecond)
						continue // no remaining work may use this obsolete snapshot
					}
					lastAliasBinding = copyAliasBinding(gl.AliasBinding)
					if accepted {
						aliasRoutedThisTick = true
						lastAlias = gl.SelAlias
						aliasRoutePending = false
						// A newly routed output is a fresh claim, even while the
						// Spotify session remains active across an alias transfer.
						capped = false
						volCanon = -1
					} else {
						lastAlias = gl.SelAlias // stop the per-tick flood; recover via the throttle below
						aliasRoutePending = true
						aliasRetryAt = time.Now().Add(3 * time.Second)
					}
				}
			}

			// Never-loud: a brand-NEW session (inactive->active) re-arms the one-shot cap. A resume of
			// your own paused session keeps gl.Active true, so it is NOT a new session — not re-capped.
			if gl.Active && !prevActive {
				capped = false
			}

			// Native attention owns effective volume only. Never write its cap or
			// another output's saved level through the ordinary manual-volume API.
			held, attentionSettled := reconcileRoomDucks(room, live, gl, owners)
			if held || !attentionSettled {
				volCanon = -1
				prevActive = gl.Active
				time.Sleep(200 * time.Millisecond)
				continue
			}

			playing := gl.Active && !gl.Paused && !gl.Stopped
			if room.Idx == 0 {
				spotifyPause.observe(gl.Active && gl.Paused && !gl.Stopped, time.Now())
			}
			released := fileExists(releasedPath(room))
			// A Spotify start on an OwnTone still suspended on the pipe (it lost
			// the HomePod to another sender, e.g. the radio) would stay silent:
			// resume it right after the start (the grace lets an ordinary
			// Native resume land first).
			if room.Idx == 0 && playing && !prevPlaying && !released {
				go func(base string) {
					time.Sleep(spotifyStartResumeGrace)
					if resumeSuspendedSpotifyOwnTone(base, func() bool { g := live.Get(); return g.Active && !g.Paused && !g.Stopped }) {
						log.Printf("rooms[%s]: Spotify start resumed a suspended OwnTone", room.ID)
						reconcileDid(bridgeRoomID(live.Get(), room.ID), "owntone_play", playerSpotify, "", "bridge", true)
					}
				}(room.OwnTone)
			}
			prevPlaying = playing
			// Spotify audio on a speaker wins over radio there (last command wins).
			if room.Idx == 0 && playing && radioOwner.playingOn("") {
				radioOwner.spotifyPlaying(spotifyRouteRoomID(gl, loadRooms()))
			}

			// Never-loud on transfer: when you move playback to ANOTHER device (e.g. pick "this Mac"
			// in Spotify), go-librespot stays Active but not-playing and reports a remembered/default
			// volume (often 100%) — NOT your level. Re-arm the one-shot cap so playback returning can't
			// blast the HomePod. A normal pause keeps the SAME volume (gl.VolPct == lastPlayVol), so this
			// never re-caps your own pause/resume; only a foreign jump above the ceiling trips it.
			if !playing && lastPlayVol >= 0 && gl.HasVol &&
				gl.VolPct > lastPlayVol && gl.VolPct > initialVolumeCap {
				capped = false
			}

			// Pause/idle retains the Native writer and its context. The manager
			// has no exact-owner release API and must never deselect outputs here.
			if playing {
				if released && !boundNativeRoute {
					// Pre-prime the configured output while still released. Pipe
					// autostart may run before the next bridge tick once it is selected.
					preprimeID := room.HomepodID
					if gl.AliasBinding != nil {
						targetRoom := roomByID(gl.AliasBinding.RoomID)
						if targetRoom == nil || targetRoom.HomepodID == "" {
							prevActive = gl.Active
							time.Sleep(200 * time.Millisecond)
							continue
						}
						preprimeID = targetRoom.HomepodID
					}
					if preprimeID == "" || !primeConfiguredStartVolume(room.OwnTone, preprimeID, false) {
						prevActive = gl.Active
						time.Sleep(200 * time.Millisecond)
						continue
					}
					if room.Idx == 0 && gl.SelAlias > 0 {
						if !aliasRoutedThisTick {
							if aliasRoutePending && !time.Now().After(aliasRetryAt) {
								time.Sleep(200 * time.Millisecond)
								continue
							}
							accepted, current := routeAliasOutputForAttentionIntent(room.OwnTone, gl.SelAlias, live, aliasRevision, att, true)
							if !current {
								time.Sleep(200 * time.Millisecond)
								continue
							}
							lastAliasBinding = copyAliasBinding(gl.AliasBinding)
							lastAlias = gl.SelAlias
							aliasRoutePending = !accepted
							if !accepted {
								aliasRetryAt = time.Now().Add(3 * time.Second)
								time.Sleep(200 * time.Millisecond)
								continue
							}
						}
						if !routeIntentCurrent(live, gl.SelAlias, aliasRevision) {
							time.Sleep(200 * time.Millisecond)
							continue
						}
						// The current alias is accepted; never first select primary A.
						_ = os.Remove(releasedPath(room))
					} else {
						selected := selectOnOwntoneAt(room.OwnTone, preprimeID)
						reconcileDid(bridgeRoomID(gl, room.ID), "select_output", playerSpotify, preprimeID, "bridge", selected)
						if !selected {
							prevActive = gl.Active
							time.Sleep(200 * time.Millisecond)
							continue
						}
						if _, ok := selectedStartOutput(room.OwnTone, preprimeID); !ok {
							prevActive = gl.Active
							time.Sleep(200 * time.Millisecond)
							continue
						}
						_ = os.Remove(releasedPath(room))
					}
					// Reclaim is a fresh output claim. An intervening AirPlay sender may have
					// left it loud; seat the one native start level before reconciling.
					restore := startLevelForOutput(preprimeID)
					if !checkedStartVolume(room.OwnTone, preprimeID) {
						prevActive = gl.Active
						time.Sleep(200 * time.Millisecond)
						continue
					}
					volCanon = restore
					capped = false // re-arm both engine and output before the reclaimed first audio
					log.Printf("[%s]: reclaim requested; restore target %d%%", room.Name, restore)
					released = false
				}
			}

			// Volume — bidirectional reconcile (decideVolume) runs in the active branch below: Spotify/HA
			// slider <-> HomePod hardware buttons, on one canonical value. Here we only handle the IDLE
			// case: while no session is active, hold the output at/under the cap so the first audio of any
			// new session can't blast (the active branch's one-shot never-loud cap takes over from there).
			if !gl.Active && !released && !boundNativeRoute && time.Now().After(prearmNext) {
				prearmNext = time.Now().Add(2 * time.Second)
				// Within a session (played less than sessionQuietAfter ago) the room keeps its level.
				if v, id, ok := owntoneOutputVolume(room.OwnTone); ok && id != "" {
					if level := startLevelForRoomVolume(roomIDForOutput(id), v); abs(v-level) > volTol {
						setOwntoneOutputVolume(room.OwnTone, id, level)
						reconcileDidVolume(roomIDForOutput(id), playerSpotify, id, level, "bridge")
					}
				}
			}

			if gl.Active && !released {
				// A fresh session starts at the single native level. The AirPlay output
				// (actual loudness) must acknowledge that level before transport; the
				// engine's quantized report may differ by the bridge tolerance. Once
				// settled, the ordinary bidirectional reconcile returns volume to the user.
				if !capped && !boundNativeRoute {
					outputID := room.HomepodID
					if gl.AliasBinding != nil {
						selectedRoom := roomByID(gl.AliasBinding.RoomID)
						if selectedRoom == nil || selectedRoom.HomepodID == "" {
							prevActive = gl.Active
							time.Sleep(200 * time.Millisecond)
							continue
						}
						outputID = selectedRoom.HomepodID
					}
					if outputID == "" || !checkedStartVolume(room.OwnTone, outputID) {
						prevActive = gl.Active
						time.Sleep(200 * time.Millisecond)
						continue // no first transport command with an unproved output level
					}
					if !gl.HasVol {
						prevActive = gl.Active
						time.Sleep(200 * time.Millisecond)
						continue // the engine's starting level is still unknown
					}
					level := startLevelForOutput(outputID)
					if abs(gl.VolPct-level) > volTol {
						setLibrespotVolumePctOwned(room.Librespot, level)
						reconcileDidVolume(bridgeRoomID(gl, room.ID), "engine", "", level, "bridge")
						volCanon = -1
						prevActive = gl.Active
						time.Sleep(200 * time.Millisecond)
						continue // await the actual engine observation, not a best-effort write
					}
					capped = true
					volCanon = level
					log.Printf("volume [%s]: fresh start primed to %d%%", room.Name, level)
				}
				otVol, otID, otVolOk := owntoneOutputVolumeForIntent(room.OwnTone, live)
				otState := owntonePlayerState(room.OwnTone)

				// Volume — BIDIRECTIONAL: Spotify/HA slider <-> HomePod hardware buttons (turn it down
				// physically and Spotify/HA follows). One canonical value + tolerance prevent echo, so our
				// own writes aren't re-read as input. NOTE: the R1/R2 oscillation came from the later
				// held-window cap re-seeding volCanon every tick — NOT from this reconcile, which is stable.
				vc, vGl, vOt := decideVolume(volCanon, gl.VolPct, gl.HasVol, otVol, otVolOk)
				volCanon = vc
				if vGl && !boundNativeRoute {
					setLibrespotVolumePctOwned(room.Librespot, vc)
					log.Printf("volume [%s]: -> Spotify %d%%", room.Name, vc)
					reconcileDidVolume(bridgeRoomID(gl, room.ID), "engine", "", vc, "bridge")
				}
				if vOt && otID != "" && !boundNativeRoute && !live.nativeManualSupported() {
					setOwntoneOutputVolume(room.OwnTone, otID, vc)
					log.Printf("volume [%s]: -> HomePod %d%%", room.Name, vc)
					reconcileDidVolume(bridgeRoomID(gl, room.ID), playerSpotify, otID, vc, "bridge")
				}
				// Remember the level only while truly playing — a transferred-away/paused tick reports a
				// foreign volume we must NOT adopt as "yours" (that's what the re-arm above keys off).
				if playing {
					lastPlayVol = vc
				}

				// Native owns logical play/pause for the current bound contract;
				// C PCM lifecycle cannot be fed back as a second transport command.
				// Suppression grants no route or action authority. Admission repeats
				// this check under the source mutex if capability arrives meanwhile.
				if boundNativeRoute || live.nativeBoundTransportSupported(intent) {
					trans = transState{canon: -1, otTarget: -1}
					transIntent = intent
					prevActive = gl.Active
					time.Sleep(200 * time.Millisecond)
					continue
				}
				// Transport — both directions, OwnTone-startup-aware (no flicker, handles rapid taps).
				nextTrans := trans
				if transIntent.run != intent.run || transIntent.phase != intent.phase || transIntent.aliasRevision != intent.aliasRevision {
					nextTrans = transState{canon: -1, otTarget: -1}
				}
				sg, so := nextTrans.decide(!gl.Paused && !gl.Stopped, otState == "play", otState != "")
				if !live.admitTransport(intent, &trans, nextTrans) {
					time.Sleep(200 * time.Millisecond)
					continue
				}
				// decide selects at most one effect. This admission commits that
				// effect (or a no-command tick); no await precedes its HTTP.
				transIntent = intent
				if sg >= 0 {
					action := "pause"
					if sg == 1 {
						action = "resume"
					}
					err := librespotTransport(room.Librespot, action)
					if err != nil {
						log.Printf("transport [%s]: Spotify %s not acknowledged: %v", room.Name, playWord(sg), err)
					} else {
						log.Printf("transport [%s]: -> Spotify %s", room.Name, playWord(sg))
					}
					kind := "librespot_pause"
					if sg == 1 {
						kind = "librespot_play"
					}
					reconcileDid(bridgeRoomID(gl, room.ID), kind, "", "", "bridge", err == nil)
				} else if so >= 0 {
					err := owntoneTransport(room.OwnTone, playWord(so))
					if err != nil {
						log.Printf("transport [%s]: HomePod %s not acknowledged: %v", room.Name, playWord(so), err)
					} else {
						log.Printf("transport [%s]: -> HomePod %s", room.Name, playWord(so))
					}
					reconcileDid(bridgeRoomID(gl, room.ID), "owntone_"+playWord(so), playerSpotify, "", "bridge", err == nil)
				}
			}
			prevActive = gl.Active
		}
		time.Sleep(200 * time.Millisecond)
	}
}

var toneMu sync.Mutex // serializes tone writes across rooms (one writer at a time is plenty)

// playTestTone writes ~2.5s of a soft sine (s16le/44100/stereo) into the room's pipe. OwnTone's
// pipe_autostart picks it up and plays it to the selected output — proving the OwnTone→AirPlay→
// HomePod leg with zero dependency on Spotify or go-librespot. Runs in a goroutine (the write
// drains at real time). tone gates THIS room's bridge so it doesn't cut the tone off; the lock
// prevents overlapping tones.
func playTestTone(pipePath string, tone *boolFlag) {
	if !toneMu.TryLock() {
		return
	}
	defer toneMu.Unlock()
	tone.Store(true)
	defer tone.Store(false)
	f, err := os.OpenFile(pipePath, os.O_WRONLY, 0)
	if err != nil {
		log.Printf("test tone: open pipe: %v", err)
		return
	}
	defer f.Close()
	// A soft, calming ~330 Hz sine with a gentle fade-in and a long fade-out (no startling
	// clicks). Deliberately quiet — meant to be just audible in a silent house at night.
	const rate = 44100
	const n = rate * 5 / 2 // 2.5 s
	const freq = 330.0
	const peak = 0.12 * 32767.0
	const attack = n * 15 / 100 // fade in over the first 15%
	const release = n / 2       // fade out over the last 50%
	buf := make([]byte, 0, n*4)
	for i := 0; i < n; i++ {
		env := 1.0
		if i < attack {
			env = float64(i) / float64(attack)
		} else if i > n-release {
			env = float64(n-i) / float64(release)
		}
		u := uint16(int16(peak * env * math.Sin(2*math.Pi*freq*float64(i)/float64(rate))))
		lo, hi := byte(u), byte(u>>8)
		buf = append(buf, lo, hi, lo, hi) // little-endian s16, L+R
	}
	if _, err := f.Write(buf); err != nil {
		log.Printf("test tone: write: %v", err)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// roomInfo is the per-room status row returned by /api/rooms (and embedded in the panel).
type roomInfo struct {
	Release     *roomReleaseProjection `json:"release,omitempty"`
	ID          string                 `json:"id"`
	Name        string                 `json:"name"`
	HomepodName string                 `json:"homepod_name"`
	HomepodID   string                 `json:"homepod_id"`
	OwntoneUp   bool                   `json:"owntone_up"`
	Playing     bool                   `json:"playing"`         // the HomePod outputs this room's source
	Source      string                 `json:"source"`          // "spotify", "radio" or ""
	State       string                 `json:"state"`           // "playing", "paused", "connecting" or "idle"
	Track       *roomTrack             `json:"track,omitempty"` // the Spotify item on this room
	// ContextURI is the playlist or album Track comes from; ContextAutoplay: it is Spotify's own choice after a list.
	// Neither is set when that is not known.
	ContextURI      string `json:"context_uri,omitempty"`
	ContextAutoplay bool   `json:"context_autoplay,omitempty"`
	// QueueMark is another value every time the room's Spotify queue changes; its content is /api/room-queue/state.
	QueueMark string `json:"queue_mark,omitempty"`
	// The engine answered but there is no unique AirPlay 2 output for the bound id.
	OutputMissing bool `json:"output_missing,omitempty"`
	// AccountSHA256 is the sha256 of the Spotify engine's logged-in canonical username, set only
	// on the room whose source is Spotify. Never the raw username; Control compares it.
	AccountSHA256 string `json:"account_sha256,omitempty"`
	// EngineAccountSHA256 is the engine's login whether or not it plays, on the primary room only.
	EngineAccountSHA256 string `json:"engine_account_sha256,omitempty"`
	// EngineAnswered, on the primary room only: false when the engine gave no answer about this read (it is busy or
	// gone). The rooms then look idle, but nobody knows whether Spotify plays or for whom.
	EngineAnswered *bool             `json:"engine_answered,omitempty"`
	Interrupted    *interruptionHint `json:"interrupted,omitempty"`
	Released       bool              `json:"released"`
	NowPlaying     string            `json:"now_playing"`
	Volume         int               `json:"volume"` // 0..100, or -1 if unknown
	Alias          bool              `json:"alias"`  // alias-mode: this room is an alias on the primary engine (no own engine)

	// Per-room settings (UX-1b): the EFFECTIVE values plus whether each is a per-room override (true)
	// or inherited from the global add-on default (false), so the panel can prefill + label them.
	GraceMinutes      int    `json:"grace_minutes"`
	GraceOverridden   bool   `json:"grace_overridden"`
	Bitrate           string `json:"bitrate"`
	BitrateOverridden bool   `json:"bitrate_overridden"`
}

// mgr is the global room supervisor + store. main() builds it; the HTTP handlers read through it.
var (
	store *roomStore
	mgr   *roomManager
)

// loadRooms is the single entry to the current room set (migrates on first boot).
func loadRooms() []*Room {
	rs, err := store.load()
	if err != nil {
		log.Printf("rooms: load failed: %v", err)
		return nil
	}
	return rs
}

// roomByID returns the current room with the given id, or nil.
func roomByID(id string) *Room {
	for _, r := range loadRooms() {
		if r.ID == id {
			return r
		}
	}
	return nil
}

// primaryRoom is room r0 (back-compat target for the legacy single-room panel calls + /api/state).
func primaryRoom() *Room {
	rs := loadRooms()
	for _, r := range rs {
		if r.ID == "r0" {
			return r
		}
	}
	if len(rs) > 0 {
		return rs[0]
	}
	return nil
}

func toneFor(id string) *boolFlag {
	if rt := mgr.runtime(id); rt != nil {
		return &rt.tonePlaying
	}
	return &boolFlag{} // detached gate if the room isn't supervised (tests / race on add)
}

// attentionFor returns a room's live duck state, or nil if the room isn't supervised (the bridge that
// consumes it isn't running, so engaging would have no effect).
func attentionFor(id string) *attention {
	if mgr == nil {
		return nil
	}
	if rt := mgr.runtime(id); rt != nil {
		return &rt.att
	}
	// An alias room plays through the primary engine and its bridge.
	primary := primaryRoom()
	if primary == nil || id == primary.ID || mgr.runtime(primary.ID) == nil || roomByID(id) == nil {
		return nil
	}
	return mgr.aliasAttention(id)
}

// attentionAuthed checks the optional shared-secret header. Open when no token is configured.
func attentionAuthed(r *http.Request) bool {
	tok := readAttentionToken()
	return tok == "" || r.Header.Get("X-PodConnect-Token") == tok
}

// startRoomBridge wires up one room's push-state pipeline: a glLive fed by runGLEvents (ws /events,
// seeded + falling back to /status polling) and the roomBridge that reads it in-memory each tick.
// Both stop when the runtime's stop channel closes (room removal / shutdown); if the room isn't
// supervised (tests / race on add) it degrades to a detached live + bridge over /status polling.
func startRoomBridge(room *Room) {
	rt := mgr.runtime(room.ID)
	if rt == nil {
		live := &glLive{}
		go runGLEvents(room, live, make(chan struct{}))
		go roomBridge(room, &boolFlag{}, live, &attention{})
		return
	}
	go runGLEvents(room, &rt.live, rt.stop)
	if room.Idx == 0 {
		go runOwnToneEvents(room.OTWSPort, rt.stop)
	}
	go roomBridge(room, &rt.tonePlaying, &rt.live, &rt.att)
	startRoomWatchdog(rt)
}

func main() {
	if integrationCommand(os.Args[1:]) {
		return
	}
	signals, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	store = newRoomStore()
	mgr = newRoomManager(store)
	// Earlier releases persisted radio custody, holds and parks. None of it may
	// survive into this release or block Spotify, so clear it before any engine starts.
	cleanupLegacyRadioState(dataDir, loadRooms())

	// Single-engine: run ONLY the primary room's engine. The other rooms are Spotify device-aliases
	// advertised on it (one session = no contention); output is routed per alias by the primary bridge.
	for _, rm := range loadRooms() {
		if rm.Idx != 0 {
			log.Printf("room %s runs as an alias on the primary engine (its own engine not started)", rm.ID)
			mgr.aliasAttention(rm.ID) // an unfinished duck from before the restart is cleaned up first
			continue
		}
		mgr.ensureRunning(rm)
		startRoomBridge(rm)
	}

	// Radio is a plain stream on its own player. It never holds a speaker for Spotify.
	radioOwner = newRadioPlayer(radioPlayerConfigFromOptions())
	go radioOwner.run(signals)
	go radioDucks.run(signals.Done())
	// Session volume: the 35 % start level returns only after 15 min of silence in a room.
	go sessionVolumeKeeper(signals.Done())
	// Desired-state reconciler: shadow mode plans and logs, never sends.
	startReconciler(readReconcileMode(), signals.Done())

	lastCount := -1

	// /api/state — back-compat single-speaker view reflecting room 0, so the existing panel/HA calls
	// keep working unchanged. Multi-room consumers should use /api/rooms.
	http.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		if playbackRevisionRequest(w, r) {
			return
		}
		rm := primaryRoom()
		var (
			devs []device
			up   bool
		)
		if rm != nil {
			devs, up = fetchOutputsFrom(rm.OwnTone)
		}
		if devs == nil {
			devs = []device{}
		}
		if up && len(devs) != lastCount {
			log.Printf("AirPlay devices visible to picker: %d", len(devs))
			lastCount = len(devs)
		}
		resp := stateResp{OwntoneUp: up, Devices: devs, Volume: -1}
		if rm != nil {
			gl, raw, _ := librespotSnapshot(r.Context(), rm.Librespot)
			resp.Speaker = rm.Name
			resp.Saved = rm.HomepodName
			resp.Playing = gl.Active && !gl.Paused && !gl.Stopped
			resp.Released = fileExists(releasedPath(rm))
			resp.NowPlaying = currentTrack(raw).nowPlaying()
			resp.Recovery = lastRoomRecovery(rm.ID)
			resp.SoundFault = roomSoundFault(rm.ID)
			resp.Heal = roomHealStats(rm.ID)
			if rc := reconcileRunning.Load(); rc != nil {
				resp.Reconcile = rc.counters()
			}
			if gl.HasVol {
				resp.Volume = gl.VolPct
			}
			// The real level is the routed HomePod output's own volume.
			rooms := loadRooms()
			if route := roomByIDIn(rooms, activeRouteRoomID(rooms, devs, gl)); route != nil {
				if idx, _ := matchOutput(devs, route.HomepodID, route.HomepodName); idx >= 0 && devs[idx].hasVolume {
					resp.Volume = devs[idx].volume
				}
			}
		}
		writeJSON(w, resp)
	})

	// /api/rooms — GET full multi-room status (one row per speaker); POST adds a speaker.
	http.HandleFunc("/api/rooms", roomsStateHandler)
	http.HandleFunc("/api/accounts", accountsHandler)
	http.HandleFunc("/api/accounts/login", accountsHandler)

	// /api/discover — live AirPlay scan (from any running OwnTone) minus HomePods already claimed by
	// a room, so the "Add speaker" picker only offers free HomePods.
	http.HandleFunc("/api/discover", func(w http.ResponseWriter, r *http.Request) {
		claimed := map[string]bool{}
		var scanBase string
		for _, rm := range loadRooms() {
			if rm.HomepodName != "" {
				claimed[strings.ToLower(rm.HomepodName)] = true
			}
			if scanBase == "" {
				scanBase = rm.OwnTone // any running OwnTone sees the whole LAN's AirPlay devices
			}
		}
		devs, up := []device{}, false
		if scanBase != "" {
			devs, up = fetchOutputsFrom(scanBase)
		}
		free := []device{}
		for _, d := range devs {
			if !claimed[strings.ToLower(d.Name)] {
				free = append(free, d)
			}
		}
		writeJSON(w, map[string]any{"owntone_up": up, "devices": free})
	})

	// POST /api/rescan — force a fresh AirPlay/mDNS discovery by restarting the primary OwnTone, which
	// re-browses the LAN from scratch. Use when a just-powered-on AirPlay device isn't in the picker yet
	// (discovery is otherwise passive — we only read OwnTone's current mDNS-built output list). Briefly
	// interrupts any audio OwnTone is currently sending. The panel then re-polls /api/discover.
	http.HandleFunc("/api/rescan", speakerRescanHandler)

	// POST /api/rooms {homepod_name, name?} — add a speaker: validate uniqueness, allocate, render,
	// spawn, select. DELETE /api/rooms/<id> — remove a speaker.
	http.HandleFunc("/api/rooms/", roomsItemHandler)

	http.HandleFunc("/api/room-switch", spotifyTakesOver(roomSwitchHandler))
	http.HandleFunc("/api/room-transport/state", transportStateHandler)
	http.HandleFunc("/api/room-transport/prepare", spotifyTakesOver(transportPrepareHandler))
	http.HandleFunc("/api/room-transport/commit", spotifyTakesOver(transportCommitHandler))
	http.HandleFunc("/api/room-volume/state", roomVolumeStateHandler)
	http.HandleFunc("/api/room-volume/prepare", spotifyTakesOver(roomVolumePrepareHandler))
	http.HandleFunc("/api/room-volume/commit", spotifyTakesOver(roomVolumeCommitHandler))
	http.HandleFunc("/api/room-volume/cancel", roomVolumeCancelHandler)
	http.HandleFunc("/api/room-volume/result", roomVolumeResultHandler)
	http.HandleFunc("/api/room-content/state", roomContentStateHandler)
	http.HandleFunc("/api/room-content/prepare", spotifyTakesOver(roomContentPrepareHandler))
	http.HandleFunc("/api/room-content/result", roomContentResultHandler)
	http.HandleFunc("/api/room-content/commit", spotifyTakesOver(roomContentCommitHandler))
	http.HandleFunc("/api/room-content/cancel", roomContentCancelHandler)
	http.HandleFunc("/api/room-move/state", roomMoveStateHandler)
	http.HandleFunc("/api/room-move/prepare", spotifyTakesOver(roomMovePrepareHandler))
	http.HandleFunc("/api/room-move/result", roomMoveResultHandler)
	http.HandleFunc("/api/room-move/commit", spotifyTakesOver(roomMoveCommitHandler))
	http.HandleFunc("/api/room-move/cancel", roomMoveCancelHandler)
	http.HandleFunc("/api/queue-occurrences", queueReadHandler)
	http.HandleFunc("/api/queue-occurrence", spotifyTakesOver(queueJumpHandler))
	http.HandleFunc("/api/room-queue/state", roomQueueStateHandler)
	http.HandleFunc("/api/room-queue/prepare", roomQueuePrepareHandler)
	http.HandleFunc("/api/room-queue/commit", roomQueueCommitHandler)
	http.HandleFunc("/api/start-volume", spotifyTakesOver(startRequest))
	http.HandleFunc("/api/start-volume/identity", startIdentityRequest)
	http.HandleFunc("/api/start-volume/commit", spotifyTakesOver(commitStartRequest))
	http.HandleFunc("/api/select", spotifyTakesOver(speakerSelectHandler))

	// Radio is a plain stream. Any Spotify command for the same speaker stops it first.
	http.HandleFunc("/api/radio/state", radioStateHandler)
	http.HandleFunc("/api/radio/action", radioActionHandler)
	http.HandleFunc("/api/radio/result", radioResultHandler)

	http.HandleFunc("/api/test", speakerTestHandler)

	http.HandleFunc("/api/release", speakerReleaseHandler)
	http.HandleFunc("/api/room-control", roomControlHandler)

	// /api/stop pauses whatever is playing on a speaker WITHOUT giving the HomePod away. It talks to
	// go-librespot LOCALLY, so it stops playback regardless of which Spotify account owns the session
	// (e.g. a family member's) — the account-agnostic "stop the music here" the Web API can't do
	// across accounts. The bridge's transState then mirrors the pause onto OwnTone.
	http.HandleFunc("/api/stop", spotifyTakesOver(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		transportRooms(w, targetRooms(r), "pause")
	}))

	// /api/play resumes playback (go-librespot resume). The bridge's transState then mirrors the
	// resume onto OwnTone. Counterpart to /api/stop for the HA integration.
	http.HandleFunc("/api/play", spotifyTakesOver(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// /api/play only RESUMES a paused session. It CANNOT play-by-query: go-librespot is a Spotify
		// Connect *receiver* with no Web API, so a ?query=<text> can't be searched/started here. Reject
		// it loudly instead of silently resuming the wrong/last track on every room (the R5 bug) — a
		// caller wanting "play X" must use the Spotify Web API: the Control integration's
		// media_player.play_media on the target speaker entity.
		if q := r.URL.Query().Get("query"); q != "" {
			log.Printf("play rejected: ?query=%q not supported — use the Web API (Control media_player.play_media)", q)
			http.Error(w, "play-by-query not supported: /api/play only resumes. Play a track via the Spotify Web API (Control media_player.play_media) on the speaker entity.", http.StatusBadRequest)
			return
		}
		transportRooms(w, resumeTargetRooms(r), "resume")
	}))

	// /api/volume sets the speaker volume (0..100) via go-librespot; the bridge mirrors the change to
	// the HomePod's OwnTone output. PUT with {"volume":<int>, "room"?:"<id>"}.
	http.HandleFunc("/api/volume", spotifyTakesOver(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Volume int    `json:"volume"`
			Room   string `json:"room"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		pct := clampPct(body.Volume)
		rooms := loadRooms()
		if body.Room != "" {
			if rm := roomByID(body.Room); rm != nil {
				rooms = []*Room{rm}
			}
		}
		if custodyMutationBlocked(w) {
			return
		}
		done, admitted := custodyMutationAdmission(w)
		if !admitted {
			return
		}
		defer done()
		for _, rm := range rooms {
			setLibrespotVolumePct(rm.Librespot, pct)
		}
		log.Printf("volume set to %d%% (via API)", pct)
		writeJSON(w, map[string]bool{"ok": true})
	}))

	// /api/attention[/release] — the duck primitive for external agents (e.g. a voice gatekeeper).
	// Extracted into package-level handlers (below) so they're testable; see attentionHandler.
	http.HandleFunc("/api/attention", attentionHandler)
	http.HandleFunc("/api/attention/release", attentionReleaseHandler)

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, indexHTML)
	})

	log.Printf("podconnect-manager listening on :%s", port)
	server := &http.Server{Addr: ":" + port}
	exited := make(chan error, 1)
	go func() { exited <- server.ListenAndServe() }()
	select {
	case <-signals.Done():
	case err := <-exited:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Printf("manager HTTP stopped: %v", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), roomShutdownTimeout)
	defer cancel()
	// Closing HTTP admission does not replace stopping the captured runtime.
	_ = server.Close()
	mgr.shutdownAll(ctx)
}

// attentionHandler serves /api/attention.
//
//	GET                                           → current per-room duck state
//	POST {room, level, owner?, ttl_ms?, fade_ms?} → engage or heartbeat-extend a room's duck
//
// Idempotent: re-POSTing the same room extends the deadline (heartbeat); if the heartbeat stops the
// duck AUTO-RELEASES at the deadline (ttl_ms clamped to maxAttentionTTL) and the bridge restores the
// pre-duck level. fade_ms is accepted and reserved (v1 is instant). Guarded by attention_token.
func attentionHandler(w http.ResponseWriter, r *http.Request) {
	if !attentionAuthed(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet {
		out := map[string]attSnapshot{}
		for _, rm := range loadRooms() {
			if a := attentionFor(rm.ID); a != nil {
				out[rm.ID] = attentionState(rm.ID, a, time.Now())
			}
		}
		writeJSON(w, map[string]any{"rooms": out})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Room     string             `json:"room"`
		Level    int                `json:"level"`
		Owner    string             `json:"owner"`
		TTLMS    int                `json:"ttl_ms"`
		FadeMS   int                `json:"fade_ms"` // reserved (v1 is instant)
		Session  string             `json:"session"`
		Begin    bool               `json:"begin"`
		Expected attentionChallenge `json:"expected"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 65537))
	if err := decoder.Decode(&body); err != nil {
		http.Error(w, "invalid attention request", http.StatusBadRequest)
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		http.Error(w, "extra attention request", http.StatusBadRequest)
		return
	}
	rm := roomByID(body.Room)
	if rm == nil {
		http.Error(w, "no such room", http.StatusNotFound)
		return
	}
	a := attentionFor(rm.ID)
	if a == nil {
		http.Error(w, "room not supervised", http.StatusServiceUnavailable)
		return
	}
	ttl := clampAttentionTTL(time.Duration(body.TTLMS) * time.Millisecond)
	owner := strings.TrimSpace(body.Owner)
	if owner == "" {
		owner = "external"
	}
	if body.Session != "" {
		if !a.engageOwned(body.Session, body.Expected, body.Begin, body.Level, owner, ttl, time.Now()) {
			if !body.Begin && a.custodyRetired(rm.ID, body.Session, body.Expected) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				writeJSON(w, map[string]any{"contract": "native_attention_v1", "outcome": "lease_retired", "room": rm.ID, "session": body.Session, "expected": body.Expected})
				return
			}
			http.Error(w, "attention owner stale or restoration pending", http.StatusConflict)
			return
		}
	} else {
		a.mu.Lock()
		owned := a.sessionNonce != "" || a.custodyBlockedLocked()
		a.mu.Unlock()
		if owned {
			http.Error(w, "strict attention owner required", http.StatusConflict)
			return
		}
		// Compatibility is desired-only; it cannot claim a native result.
		a.engage(body.Level, -1, owner, ttl, time.Now())
	}

	log.Printf("attention [%s]: conversation asks for %d%% (owner=%s ttl=%s)", rm.Name, clampPct(body.Level), owner, ttl)
	writeJSON(w, attentionState(rm.ID, a, time.Now()))
}

// attentionReleaseHandler serves POST /api/attention/release — end a room's duck now; the bridge
// restores the pre-duck level on its next tick.
func attentionReleaseHandler(w http.ResponseWriter, r *http.Request) {
	if !attentionAuthed(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Room     string             `json:"room"`
		Session  string             `json:"session"`
		Expected attentionChallenge `json:"expected"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 65537))
	if err := decoder.Decode(&body); err != nil {
		http.Error(w, "invalid attention request", http.StatusBadRequest)
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		http.Error(w, "extra attention request", http.StatusBadRequest)
		return
	}
	rm := roomByID(body.Room)
	if rm == nil {
		http.Error(w, "no such room", http.StatusNotFound)
		return
	}
	if a := attentionFor(rm.ID); a != nil {
		if body.Session != "" {
			if snap, ok := a.custodyRelease(body.Session, body.Expected); ok {
				writeJSON(w, snap)
				return
			}
			if !a.releaseOwned(body.Session, body.Expected) {
				if snap, never := a.neverAdmitted(body.Session); never {
					writeJSON(w, snap)
					return
				}
				http.Error(w, "attention owner stale", http.StatusConflict)
				return
			}
		} else {
			a.mu.Lock()
			owned := a.sessionNonce != "" || a.custodyBlockedLocked()
			a.mu.Unlock()
			if owned {
				http.Error(w, "strict attention owner required", http.StatusConflict)
				return
			}
			a.release()
		}
		log.Printf("attention [%s]: release requested", rm.Name)
		writeJSON(w, attentionState(rm.ID, a, time.Now()))
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// targetRooms resolves which rooms a transport/release request applies to: a "room" query param
// selects one; otherwise all rooms (preserves the legacy "all speakers" behavior).
// resumeTargetRooms is the one room a resume plays in: the named room, or
// without a name the engine's own room. Never every room: there is one engine.
func resumeTargetRooms(r *http.Request) []*Room {
	if r.URL.Query().Get("room") != "" {
		return targetRooms(r)
	}
	primary := primaryRoom()
	if primary == nil {
		return nil
	}
	if room := roomByID(spotifyRouteRoomID(librespotStatus(primary.Librespot), loadRooms())); room != nil {
		return []*Room{room}
	}
	return []*Room{primary}
}

func targetRooms(r *http.Request) []*Room {
	if id := r.URL.Query().Get("room"); id != "" {
		if rm := roomByID(id); rm != nil {
			return []*Room{rm}
		}
		return nil
	}
	return loadRooms()
}

// roomsItemHandler serves POST /api/rooms (add) and DELETE /api/rooms/<id> (remove). It's registered
// on "/api/rooms/" but POST /api/rooms (no trailing slash) is routed here too via the explicit check.
func roomsItemHandler(w http.ResponseWriter, r *http.Request) {
	// POST /api/rooms/<id>/rename is the per-room rename override (distinct from POST /api/rooms add).
	if strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/rename") {
		renameRoomHandler(w, r)
		return
	}
	// POST /api/rooms/<id>/settings is the per-room grace/bitrate override (UX-1b).
	if strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/settings") {
		roomSettingsHandler(w, r)
		return
	}
	switch r.Method {
	case http.MethodPost:
		var body struct {
			HomepodName string `json:"homepod_name"`
			HomepodID   string `json:"homepod_id"`
			Name        string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		// Capture the chosen HomePod's live OwnTone id (the stable binding) so an Apple-Home rename
		// can't later break the match. Resolve from any running OwnTone if the client didn't send it.
		homepodID := strings.TrimSpace(body.HomepodID)
		if homepodID == "" && strings.TrimSpace(body.HomepodName) != "" {
			for _, rm := range loadRooms() {
				if devs, _ := fetchOutputsFrom(rm.OwnTone); devs != nil {
					for _, d := range devs {
						if strings.EqualFold(d.Name, body.HomepodName) {
							homepodID = d.ID
							break
						}
					}
				}
				if homepodID != "" {
					break
				}
			}
		}
		rm, err := store.addRoom(body.Name, body.HomepodName, homepodID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Single-engine: the new room is an ALIAS on the primary engine, not its own engine (a second
		// go-librespot would contend on the one account and destabilise the primary's OwnTone). Re-render
		// + restart the primary so it advertises the updated alias list; routeAliasOutput then sends audio
		// to the new HomePod when it's picked.
		if pr := primaryRoom(); pr != nil {
			_ = renderGLConfig(pr)
			if rt := mgr.runtime(pr.ID); rt != nil {
				rt.restartGL()
			}
			log.Printf("added %q as an alias on the primary engine (re-advertising)", rm.Name)
		}
		writeJSON(w, map[string]any{"ok": true, "id": rm.ID, "name": rm.Name})
	case http.MethodDelete:
		id := strings.TrimPrefix(r.URL.Path, "/api/rooms/")
		id = strings.Trim(id, "/")
		if id == "" {
			http.Error(w, "missing room id", http.StatusBadRequest)
			return
		}
		if custodyMutationBlocked(w) {
			return
		}
		done, admitted := custodyDeleteAdmission(w, id)
		if !admitted {
			return
		}
		defer done()
		if err := mgr.removeRoom(id); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// renameRoomHandler serves POST /api/rooms/<id>/rename {name}. It records a user override (NameManual)
// so the self-heal loop won't auto-rename the room back, then re-renders + restarts that room's
// go-librespot so the Connect device + HA entity adopt the new name.
func renameRoomHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/rooms/")
	id := strings.TrimSuffix(strings.Trim(rest, "/"), "/rename")
	id = strings.Trim(id, "/")
	if id == "" {
		http.Error(w, "missing room id", http.StatusBadRequest)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	name := strings.TrimSpace(body.Name)
	if name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	rm := roomByID(id)
	if rm == nil {
		http.Error(w, "no such room", http.StatusNotFound)
		return
	}
	store.setNameManual(id, name)
	rm.Name = name
	if setGLDeviceName(rm, name) {
		log.Printf("rooms[%s]: renamed to %q (restarting go-librespot)", id, name)
		if rt := mgr.runtime(id); rt != nil {
			go rt.restartGL()
		}
	}
	writeJSON(w, map[string]any{"ok": true, "id": id, "name": name})
}

// roomSettingsHandler serves POST /api/rooms/<id>/settings {grace_minutes?:int|null, bitrate?:string}
// — the per-room override of the global grace/bitrate defaults (UX-1b). grace_minutes is honored LIVE
// by the bridge (no restart). A CHANGED bitrate is baked into go-librespot's config.yml, so we
// re-render that room's config + restart its go-librespot. Both fields are optional; an omitted
// grace_minutes leaves the override untouched, an explicit null clears it back to inherit.
func roomSettingsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/rooms/")
	id := strings.TrimSuffix(strings.Trim(rest, "/"), "/settings")
	id = strings.Trim(id, "/")
	if id == "" {
		http.Error(w, "missing room id", http.StatusBadRequest)
		return
	}
	rm := roomByID(id)
	if rm == nil {
		http.Error(w, "no such room", http.StatusNotFound)
		return
	}
	// Defensive decode: distinguish "field absent" from "explicit null" for grace so omitting it
	// leaves the override as-is, while null clears it. json.RawMessage captures that distinction.
	var body struct {
		GraceMinutes json.RawMessage `json:"grace_minutes"`
		Bitrate      string          `json:"bitrate"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err != io.EOF {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	// grace: absent -> keep current; null -> clear (nil); number -> override.
	grace := rm.GraceMinutes
	if len(body.GraceMinutes) > 0 {
		trimmed := strings.TrimSpace(string(body.GraceMinutes))
		if trimmed == "null" {
			grace = nil
		} else {
			var n int
			if err := json.Unmarshal(body.GraceMinutes, &n); err != nil {
				http.Error(w, "grace_minutes must be an integer or null", http.StatusBadRequest)
				return
			}
			grace = &n
		}
	}
	bitrateChanged, err := store.setRoomSettings(id, grace, body.Bitrate)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Reflect the persisted bitrate on the in-memory room so the re-render writes the new value.
	if strings.TrimSpace(body.Bitrate) != "" {
		rm.Bitrate = strings.TrimSpace(body.Bitrate)
	}
	if bitrateChanged {
		if rerr := renderGLConfig(rm); rerr != nil {
			log.Printf("rooms[%s]: re-render after bitrate change failed: %v", id, rerr)
		}
		log.Printf("rooms[%s]: bitrate -> %s (restarting go-librespot)", id, rm.Bitrate)
		if rt := mgr.runtime(id); rt != nil {
			go rt.restartGL()
		}
	}
	log.Printf("rooms[%s]: settings saved (grace=%v bitrate=%q)", id, grace, rm.Bitrate)
	writeJSON(w, map[string]bool{"ok": true})
}

const indexHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>PodConnect</title>
<style>
  /* Theme tokens. color-scheme drives the native form controls; the explicit dark overrides below
     keep the surfaces/borders/pills readable in both schemes (HA Ingress can be either). */
  :root {
    color-scheme: light dark;
    --bg: transparent;
    --fg: #1c1c1e;
    --fg-dim: #6b6b70;
    --card: rgba(255,255,255,.66);
    --card-elev: 0 1px 2px rgba(0,0,0,.05), 0 1px 3px rgba(0,0,0,.04);
    --border: rgba(120,120,128,.28);
    --border-strong: rgba(120,120,128,.45);
    --field: rgba(255,255,255,.5);
    --accent: #0a84ff;
    --accent-soft: rgba(10,132,255,.12);
    --danger: #ff3b30;
    --danger-soft: rgba(255,59,48,.12);
    /* status palette */
    --green: #1f9e57;   --green-bg: rgba(48,209,88,.16);
    --grey: #6b6b70;    --grey-bg: rgba(120,120,128,.16);
    --blue: #0a84ff;    --blue-bg: rgba(10,132,255,.14);
    --amber: #b8730a;   --amber-bg: rgba(255,159,10,.18);
    --red: #d93025;     --red-bg: rgba(255,59,48,.15);
  }
  @media (prefers-color-scheme: dark) {
    :root {
      --fg: #f2f2f7;
      --fg-dim: #9a9aa0;
      --card: rgba(118,118,128,.12);
      --card-elev: 0 1px 2px rgba(0,0,0,.25);
      --border: rgba(120,120,128,.32);
      --border-strong: rgba(120,120,128,.5);
      --field: rgba(118,118,128,.16);
      --accent-soft: rgba(10,132,255,.22);
      --green: #4ade80;   --green-bg: rgba(48,209,88,.2);
      --grey: #a0a0a6;    --grey-bg: rgba(120,120,128,.22);
      --blue: #6cb6ff;    --blue-bg: rgba(10,132,255,.22);
      --amber: #ffb340;   --amber-bg: rgba(255,159,10,.22);
      --red: #ff6b60;     --red-bg: rgba(255,59,48,.22);
    }
  }

  * { box-sizing: border-box; }
  body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, system-ui, sans-serif;
         margin: 0; padding: 20px 16px 40px; color: var(--fg); background: var(--bg);
         -webkit-font-smoothing: antialiased; line-height: 1.45; }
  .wrap { max-width: 560px; margin: 0 auto; }

  h1 { font-size: 1.4rem; font-weight: 700; letter-spacing: -.01em; margin: 0 0 2px; }
  .sub { margin: 0 0 8px; color: var(--fg-dim); font-size: .88rem; }

  .section { margin-top: 30px; }
  .section > h2 { font-size: .82rem; font-weight: 700; text-transform: uppercase;
                  letter-spacing: .05em; color: var(--fg-dim); margin: 0 0 12px; }

  /* Inline status banners (engine-up / now-playing / add-flow scan results). */
  .status { padding: 11px 14px; border-radius: 12px; font-size: .88rem; margin-bottom: 14px;
            background: var(--grey-bg); border: 1px solid transparent; color: var(--fg); }
  .status.ok    { background: var(--green-bg); border-color: var(--green-bg); color: var(--fg); }
  .status.warn  { background: var(--amber-bg); border-color: var(--amber-bg); color: var(--fg); }

  .list { display: flex; flex-direction: column; gap: 10px; }

  /* Speaker cards. */
  .room { padding: 16px; border-radius: 16px; border: 1px solid var(--border);
          background: var(--card); box-shadow: var(--card-elev); }
  .room .top { display: flex; align-items: center; gap: 10px; }
  .room .rname { flex: 1; font-weight: 700; font-size: 1.02rem; letter-spacing: -.01em;
                 overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .room .meta { margin-top: 5px; font-size: .82rem; color: var(--fg-dim); }
  .room .meta .np { color: var(--accent); }
  .room .ctl { display: flex; gap: 7px; margin-top: 13px; flex-wrap: wrap; }

  /* Status pills (speaker state). One base + a color modifier per state. */
  .pill { flex: none; font-size: .7rem; font-weight: 700; letter-spacing: .02em;
          padding: 3px 9px; border-radius: 999px; white-space: nowrap;
          display: inline-flex; align-items: center; gap: 5px; }
  .pill::before { content: ""; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
  .pill-playing  { color: var(--green); background: var(--green-bg); }
  .pill-idle     { color: var(--grey);  background: var(--grey-bg); }
  .pill-released { color: var(--blue);  background: var(--blue-bg); }
  .pill-starting { color: var(--amber); background: var(--amber-bg); }
  .pill-auth     { color: var(--red);   background: var(--red-bg); }
  .pill-main     { color: var(--accent); background: var(--accent-soft); }
  .pill.plain::before { display: none; } /* small inline tags (main / needs-verification / playing here) */

  /* Primary speaker card — subtle accent tint so the top card quietly reads as "main". */
  .room.primary { border-color: var(--accent); background: var(--accent-soft); }
  /* HomePod re-point block inside the primary card's settings drawer. */
  .hpsub { font-size: .82rem; font-weight: 700; color: var(--fg-dim); margin-top: 2px; }
  .hpmsg { font-size: .76rem; color: var(--fg-dim); line-height: 1.4; min-height: 1em; }

  /* Buttons. */
  button { font: inherit; font-weight: 600; font-size: .9rem; padding: 10px 16px; border-radius: 10px;
           border: 1px solid transparent; cursor: pointer; background: var(--accent); color: #fff;
           transition: filter .12s, background .12s, border-color .12s; }
  button:hover:not(:disabled) { filter: brightness(1.06); }
  button:active:not(:disabled) { filter: brightness(.94); }
  button:disabled { opacity: .42; cursor: default; }
  button.ghost { background: transparent; color: var(--fg); border-color: var(--border-strong); }
  button.ghost:hover:not(:disabled) { background: var(--grey-bg); filter: none; }
  button.danger { background: transparent; color: var(--danger); border-color: var(--danger-soft); }
  button.danger:hover:not(:disabled) { background: var(--danger-soft); filter: none; }
  .room button, .ctl button { padding: 7px 12px; font-size: .8rem; border-radius: 9px; }

  .actions { display: flex; gap: 10px; margin-top: 16px; flex-wrap: wrap; }

  .hint { margin-top: 16px; font-size: .8rem; color: var(--fg-dim); line-height: 1.5; }

  /* In-panel changelog (What's new) — a quiet, collapsible release history. */
  .changelog { margin-top: 26px; border-top: 1px solid var(--border); padding-top: 14px; }
  .changelog > summary { cursor: pointer; font-size: .82rem; font-weight: 700; text-transform: uppercase;
                         letter-spacing: .05em; color: var(--fg-dim); list-style: none; }
  .changelog > summary::-webkit-details-marker { display: none; }
  .changelog > summary::before { content: "▸ "; }
  .changelog[open] > summary::before { content: "▾ "; }
  .changelog .rel { margin-top: 14px; }
  .changelog .rel h3 { margin: 0 0 4px; font-size: .9rem; font-weight: 700; letter-spacing: -.01em; }
  .changelog .rel .when { font-weight: 400; color: var(--fg-dim); font-size: .82rem; }
  .changelog .rel ul { margin: 4px 0 0; padding-left: 18px; }
  .changelog .rel li { font-size: .82rem; color: var(--fg-dim); line-height: 1.5; margin: 2px 0; }
  .err { color: var(--danger); font-size: .82rem; margin-top: 8px; }

  /* HomePod picker rows (radio cards). */
  .row { display: flex; align-items: center; gap: 12px; padding: 13px 15px; border-radius: 13px;
         border: 1px solid var(--border); background: var(--card); cursor: pointer;
         transition: border-color .14s, background .14s; }
  .row:hover { border-color: var(--accent); background: var(--accent-soft); }
  .row:has(input:checked) { border-color: var(--accent); background: var(--accent-soft); }
  .row.active { border-color: var(--green); }
  .row input { width: 19px; height: 19px; accent-color: var(--accent); flex: none; margin: 0; }
  .name { flex: 1; font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

  /* Per-room settings drawer. */
  .settings { margin-top: 12px; padding: 14px; border-radius: 12px; border: 1px solid var(--border);
              background: var(--grey-bg); display: flex; flex-direction: column; gap: 12px; }
  .settings .field { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
  .settings label { font-size: .82rem; font-weight: 600; min-width: 104px; }
  .settings input[type=number], .settings select { font: inherit; padding: 7px 9px; border-radius: 9px;
              border: 1px solid var(--border-strong); background: var(--field); color: inherit; }
  .settings input[type=number] { width: 84px; }
  .settings .shint { font-size: .76rem; color: var(--fg-dim); line-height: 1.4; }
  .settings .srow { display: flex; gap: 8px; }

  @media (max-width: 420px) {
    body { padding: 16px 12px 36px; }
    h1 { font-size: 1.28rem; }
    .room button, .ctl button, .actions button { flex: 1 1 calc(50% - 4px); }
  }
</style>
</head>
<body>
<div class="wrap">
  <h1>PodConnect speakers</h1>

  <div class="section">
    <h2>Your speakers</h2>
    <div id="rooms" class="list"></div>
    <div class="actions">
      <button id="addbtn">＋ Add speaker</button>
    </div>
    <div id="addpanel" style="display:none">
      <div id="addstatus" class="status warn">Scanning for free AirPlay devices…</div>
      <div id="addlist" class="list"></div>
      <div class="actions">
        <button id="addsave" disabled>Add this HomePod</button>
        <button id="addrescan" class="ghost" title="Restart the audio engine to re-scan the network — use if a just-powered-on device is missing">⟳ Rescan</button>
        <button id="addcancel" class="ghost">Cancel</button>
      </div>
      <p id="rescanstatus" role="status"></p>
      <p id="adderr" class="err"></p>
    </div>
  </div>

  <p class="hint">The top speaker is your <b>main</b> one — open its <b>⚙ Settings</b> to switch its
  HomePod or release it for other apps. <b>＋ Add speaker</b> binds a new one to a free HomePod, live.
  <b>⏹ Stop</b> pauses a speaker no matter whose Spotify is playing. A speaker appears in Home Assistant
  once you've played to it from Spotify at least once.</p>

  <details class="changelog">
    <summary>What's new</summary>
    <div class="rel">
      <h3>0.26.0 <span class="when">— 2026-06-29</span></h3>
      <ul>
        <li>The <b>＋ Add speaker</b> list now <b>auto-refreshes</b> while it's open — an AirPlay device you power on mid-flow appears on its own, no need to close and reopen (your selection is kept).</li>
        <li>New <b>⟳ Rescan</b> button forces a fresh network scan (restarts the audio engine) for a device the engine missed entirely — briefly interrupts playback.</li>
      </ul>
    </div>
    <div class="rel">
      <h3>0.21.0 <span class="when">— 2026-06-22</span></h3>
      <ul><li>Physically turning the HomePod volume up/down works again (and moves the Spotify/HA slider) — restored without the jumping, by keeping the simple one-shot never-loud cap instead of the old held-window.</li></ul>
    </div>
    <div class="rel">
      <h3>0.20.0 <span class="when">— 2026-06-22</span></h3>
      <ul>
        <li>Volume is back to <b>standard Spotify Connect</b>: Spotify owns the level, the HomePod just follows it. Removed the custom two-way relay that caused the jumping/blasting.</li>
        <li>Resuming your own paused music keeps your volume; only a brand-new session is gently capped so it can't start at full blast.</li>
        <li>Trade-off: a HomePod hardware button no longer moves the Spotify slider back.</li>
      </ul>
    </div>
    <div class="rel">
      <h3>0.19.0 <span class="when">— 2026-06-22</span></h3>
      <ul><li>"Play &lt;song&gt;" via voice no longer un-pauses random old music on every speaker — PodConnect now rejects play-by-query (that belongs to the Spotify Web API, not the local engine).</li></ul>
    </div>
    <div class="rel">
      <h3>0.18.0 <span class="when">— 2026-06-22</span></h3>
      <ul>
        <li>Fixed volume jumping around on a fresh claim — the cap now holds one steady level instead of fighting Spotify each tick.</li>
        <li>Picking a HomePod no longer drops the Connect speaker in the Spotify app on every tap — use the new <b>Save HomePod</b> button to confirm a change.</li>
      </ul>
    </div>
    <div class="rel">
      <h3>0.17.0 <span class="when">— 2026-06-22</span></h3>
      <ul>
        <li>Never-loud, properly: a freshly-claimed speaker can no longer blast at 100%. The cap now holds for a few seconds across the claim and clamps to your own last level — so resuming after a grace-release returns to <i>your</i> volume, not a hard 35%.</li>
        <li>This panel now shows a <b>What's new</b> changelog per release.</li>
      </ul>
    </div>
    <div class="rel">
      <h3>0.16.0 <span class="when">— 2026-06-22</span></h3>
      <ul><li>First never-loud pass: cap the HomePod output the moment a speaker is claimed (later hardened in 0.17.0).</li></ul>
    </div>
    <div class="rel">
      <h3>0.15.0 <span class="when">— 2026-06-22</span></h3>
      <ul><li>Panel cleanup: the top card <i>is</i> the primary (subtle highlight + “main” pill); the HomePod picker and Release moved into its ⚙ Settings. No more separate picker section.</li></ul>
    </div>
    <div class="rel">
      <h3>0.14.0 <span class="when">— 2026-06-20</span></h3>
      <ul><li>Attention/duck API (<code>/api/attention</code>) so an external voice assistant can dip a room's music while it talks, with a crash-safe auto-release.</li></ul>
    </div>
  </details>
</div>
<script>
var chosen = null;
var addChosen = null;
var addChosenId = null;
var r0SettingsOpen = false; // keep the primary card's settings drawer open across 5s refreshes

// --- Multi-room list (/api/rooms) ---
async function loadRooms() {
  var data;
  try { data = await (await fetch('api/rooms?include_release=1', {cache:'no-store'})).json(); }
  catch (e) { return; }
  var wrap = document.getElementById('rooms');
  wrap.innerHTML = '';
  (data.rooms || []).forEach(function (rm) {
    var isPrimary = (rm.id === 'r0');
    var box = document.createElement('div'); box.className = 'room' + (isPrimary ? ' primary' : '');
    var top = document.createElement('div'); top.className = 'top';
    var nm = document.createElement('span'); nm.className = 'rname'; nm.textContent = rm.name;
    top.appendChild(nm);
    if (isPrimary) { var mp = document.createElement('span'); mp.className = 'pill plain pill-main'; mp.textContent = 'main'; top.appendChild(mp); }
    var badge = document.createElement('span'); badge.className = 'pill';
    if (rm.alias) { badge.classList.add('pill-idle'); badge.textContent = 'alias'; badge.title = 'Selectable in Spotify as an alias on the main engine (no own engine).'; }
    else if (rm.released) { badge.classList.add('pill-released'); badge.textContent = 'released'; }
    else if (rm.playing) { badge.classList.add('pill-playing'); badge.textContent = 'Spotify active'; }
    else if (rm.owntone_up) { badge.classList.add('pill-idle'); badge.textContent = 'idle'; }
    else { badge.classList.add('pill-starting'); badge.textContent = 'starting…'; }
    top.appendChild(badge);
    box.appendChild(top);
    var meta = document.createElement('div'); meta.className = 'meta';
    meta.appendChild(document.createTextNode('HomePod: ' + (rm.homepod_name || '(auto)')));
    if (rm.now_playing) {
      var np = document.createElement('span'); np.className = 'np'; np.textContent = '  •  ' + rm.now_playing;
      meta.appendChild(np);
    }
    box.appendChild(meta);
    var ctl = document.createElement('div'); ctl.className = 'ctl';
    var t = document.createElement('button'); t.className = 'ghost'; t.textContent = '🔊 Test';
    t.onclick = function () { fetch('api/test', { method:'POST', headers:{'Content-Type':'application/json'}, body: JSON.stringify({ room: rm.id }) }); };
    var st = document.createElement('button'); st.className = 'ghost'; st.textContent = '⏹ Stop';
    st.onclick = async function () {
      st.disabled = true;
      try {
        var response = await fetch('api/stop?room=' + encodeURIComponent(rm.id), { method:'POST' });
        if (!response.ok) { alert('Could not confirm that the speaker stopped. Please check the speaker and its connection.'); }
      } catch (e) {
        alert('Could not reach the speaker service. Stop was not confirmed.');
      } finally {
        st.disabled = false;
      }
    };
    var ren = document.createElement('button'); ren.className = 'ghost'; ren.textContent = '✎ Rename';
    ren.onclick = async function () {
      var nv = prompt('Rename this speaker (the Spotify Connect device + HA entity follow):', rm.name);
      if (nv === null) return;
      nv = nv.trim();
      if (!nv || nv === rm.name) return;
      try {
        var r = await fetch('api/rooms/' + encodeURIComponent(rm.id) + '/rename', { method:'POST', headers:{'Content-Type':'application/json'}, body: JSON.stringify({ name: nv }) });
        if (!r.ok) { alert(await r.text()); return; }
      } catch (e) { alert('Could not rename the speaker.'); return; }
      await loadRooms();
    };
    var cog = document.createElement('button'); cog.className = 'ghost'; cog.textContent = '⚙ Settings';
    ctl.appendChild(t); ctl.appendChild(st); ctl.appendChild(ren); ctl.appendChild(cog);
    if (rm.id !== 'r0') {
      var rmv = document.createElement('button'); rmv.className = 'danger'; rmv.textContent = '🗑 Remove';
      rmv.onclick = async function () {
        if (!confirm('Remove speaker "' + rm.name + '"? Its HomePod is freed for other apps.')) return;
        await fetch('api/rooms/' + encodeURIComponent(rm.id), { method:'DELETE' });
        await loadRooms();
      };
      ctl.appendChild(rmv);
    }
    box.appendChild(ctl);

    // Per-room settings panel (grace minutes + bitrate). Hidden until ⚙ Settings is clicked.
    var sp = document.createElement('div'); sp.className = 'settings';
    sp.style.display = (isPrimary && r0SettingsOpen) ? '' : 'none';
    var gField = document.createElement('div'); gField.className = 'field';
    var gLabel = document.createElement('label'); gLabel.textContent = 'Grace minutes';
    var gInput = document.createElement('input'); gInput.type = 'number'; gInput.min = '0'; gInput.max = '120';
    gInput.value = rm.grace_minutes;
    gField.appendChild(gLabel); gField.appendChild(gInput); sp.appendChild(gField);
    var bField = document.createElement('div'); bField.className = 'field';
    var bLabel = document.createElement('label'); bLabel.textContent = 'Bitrate';
    var bSelect = document.createElement('select');
    ['96','160','320'].forEach(function (v) {
      var o = document.createElement('option'); o.value = v; o.textContent = v + ' kbps';
      if (String(rm.bitrate) === v) o.selected = true;
      bSelect.appendChild(o);
    });
    bField.appendChild(bLabel); bField.appendChild(bSelect); sp.appendChild(bField);
    var sh = document.createElement('div'); sh.className = 'shint';
    sh.textContent = 'Defaults come from the add-on options' +
      ' (grace ' + (rm.grace_overridden ? 'overridden' : 'inherited') +
      ', bitrate ' + (rm.bitrate_overridden ? 'overridden' : 'inherited') + ').' +
      ' Clear grace to inherit the global default.';
    sp.appendChild(sh);

    // Primary speaker only: re-point its HomePod + release, folded in from the old separate section.
    if (isPrimary) {
      var hl = document.createElement('div'); hl.className = 'hpsub'; hl.textContent = 'Plays to HomePod'; sp.appendChild(hl);
      var hp = document.createElement('div'); hp.className = 'list'; hp.id = 'hppicker'; sp.appendChild(hp);
      var hpm = document.createElement('p'); hpm.className = 'hpmsg'; hpm.id = 'hpmsg'; sp.appendChild(hpm);
      var hrow = document.createElement('div'); hrow.className = 'srow';
      // Explicit Save — picking a HomePod restarts go-librespot (the Connect device blips in the
      // Spotify app), so DON'T apply on every radio tap; apply once when the user confirms.
      var hsave = document.createElement('button'); hsave.id = 'hpsave'; hsave.textContent = 'Save HomePod'; hsave.disabled = true;
      hsave.onclick = async function () {
        if (chosen === null) return;
        hsave.disabled = true;
        var m = document.getElementById('hpmsg'); if (m) m.textContent = 'Switching to ' + chosen + '… (the Connect device briefly re-appears in Spotify)';
        await fetch('api/select', { method:'POST', headers:{'Content-Type':'application/json'}, body: JSON.stringify({ name: chosen }) });
        chosen = null; await load();
      };
      var hauto = document.createElement('button'); hauto.className = 'ghost'; hauto.textContent = 'Auto (no fixed HomePod)';
      hauto.onclick = async function () {
        var m = document.getElementById('hpmsg'); if (m) m.textContent = 'Cleared — auto-picks a free HomePod.';
        await fetch('api/select', { method:'POST', headers:{'Content-Type':'application/json'}, body: JSON.stringify({ name: '' }) });
        chosen = null; await load();
      };
      var hrel = document.createElement('button'); hrel.className = 'ghost'; hrel.textContent = '⏏ Release for other apps';
      hrel.onclick = async function () {
        var m = document.getElementById('hpmsg');
        var binding = rm.release && rm.release.owner_binding_id;
        if (!/^[a-f0-9]{64}$/.test(binding || '') || typeof rm.id !== 'string' || !rm.id || !window.crypto || !window.crypto.getRandomValues) {
          if (m) m.textContent = 'Release is unavailable for this room. Refresh its current state.';
          return;
        }
        var random = new Uint8Array(16); window.crypto.getRandomValues(random);
        var requestId = Array.from(random, function (v) { return v.toString(16).padStart(2, '0'); }).join('');
        hrel.disabled = true;
        if (m) m.textContent = 'Releasing the current connection…';
        var result = null;
        var confirmed = false;
        try {
          var response = await fetch('api/release', { method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({ room_id:rm.id, expected_binding_id:binding, request_id:requestId }) });
          result = await response.json();
          confirmed = response.ok;
        } catch (e) {}
        if (!result || result.outcome === 'unknown') {
          var controller = new AbortController();
          var deadline = setTimeout(function () { controller.abort(); }, 5000);
          try {
            var settled = await fetch('api/release?request_id=' + encodeURIComponent(requestId), { method:'GET', cache:'no-store', signal:controller.signal });
            result = await settled.json();
            confirmed = settled.ok;
          } catch (e) { result = null; }
          finally { clearTimeout(deadline); }
        }
        if (confirmed && result && result.schema === 'podconnect.release_result.v1' && result.ok === true && result.outcome === 'retired' && result.terminal === true && result.contexts_drained === true && result.retry_allowed === false && result.physical_result_verified === false) {
          if (m) m.textContent = 'Connection released. Press play in Spotify to connect again.';
        } else if (m) m.textContent = 'Release outcome is unknown or rejected. Refresh the current state; do not repeat this request.';
      };
      hrow.appendChild(hsave); hrow.appendChild(hauto); hrow.appendChild(hrel); sp.appendChild(hrow);
    }

    var serr = document.createElement('p'); serr.className = 'err'; sp.appendChild(serr);
    var srow = document.createElement('div'); srow.className = 'srow';
    var ssave = document.createElement('button'); ssave.textContent = 'Save settings';
    var sclose = document.createElement('button'); sclose.className = 'ghost'; sclose.textContent = 'Close';
    srow.appendChild(ssave); srow.appendChild(sclose); sp.appendChild(srow);
    cog.onclick = function () {
      var open = sp.style.display === 'none';
      sp.style.display = open ? '' : 'none';
      if (isPrimary) { r0SettingsOpen = open; if (open) load(); } // fill the HomePod picker right away
    };
    sclose.onclick = function () { sp.style.display = 'none'; if (isPrimary) r0SettingsOpen = false; };
    ssave.onclick = async function () {
      serr.textContent = ''; ssave.disabled = true;
      var gv = gInput.value.trim();
      var payload = { bitrate: bSelect.value };
      payload.grace_minutes = (gv === '') ? null : parseInt(gv, 10);
      try {
        var r = await fetch('api/rooms/' + encodeURIComponent(rm.id) + '/settings', { method:'POST', headers:{'Content-Type':'application/json'}, body: JSON.stringify(payload) });
        if (!r.ok) { serr.textContent = await r.text(); ssave.disabled = false; return; }
      } catch (e) { serr.textContent = 'Could not save settings.'; ssave.disabled = false; return; }
      ssave.disabled = false;
      await loadRooms();
    };
    box.appendChild(sp);

    wrap.appendChild(box);
  });
}

// --- Add-speaker flow (/api/discover + POST /api/rooms) ---
// Discovery is passive (we read OwnTone's current mDNS-built output list), so while the picker is open
// we auto-refresh it every few seconds — a device that powers on / announces mid-flow appears without
// reopening. The selection is preserved across refreshes. "Rescan" forces a fresh browse by restarting
// OwnTone (for a device OwnTone missed entirely).
var addPoll = null;
function startAddPoll() { stopAddPoll(); addPoll = setInterval(loadDiscover, 3000); }
function stopAddPoll() { if (addPoll) { clearInterval(addPoll); addPoll = null; } }
async function loadDiscover() {
  var data;
  try { data = await (await fetch('api/discover', {cache:'no-store'})).json(); }
  catch (e) { return; }
  var st = document.getElementById('addstatus');
  var list = document.getElementById('addlist');
  list.innerHTML = '';
  if (!data.owntone_up) { st.textContent = 'Audio engine starting…'; st.className = 'status warn'; document.getElementById('addsave').disabled = true; return; }
  if (!data.devices.length) { st.textContent = 'No free AirPlay devices found (all claimed, or still scanning)…'; st.className = 'status warn'; document.getElementById('addsave').disabled = true; return; }
  st.textContent = data.devices.length + ' free AirPlay device(s) — pick one'; st.className = 'status ok';
  var stillThere = false;
  data.devices.forEach(function (d) {
    var row = document.createElement('label'); row.className = 'row';
    var rb = document.createElement('input'); rb.type = 'radio'; rb.name = 'addhp'; rb.value = d.name;
    if (addChosen === d.name) { rb.checked = true; addChosenId = d.id; stillThere = true; }
    rb.onchange = function () { addChosen = d.name; addChosenId = d.id; document.getElementById('addsave').disabled = false; };
    var nm = document.createElement('span'); nm.className = 'name'; nm.textContent = d.name;
    row.appendChild(rb); row.appendChild(nm);
    if (d.needs_auth) { var b = document.createElement('span'); b.className = 'pill plain pill-auth'; b.textContent = 'needs verification'; row.appendChild(b); }
    list.appendChild(row);
  });
  document.getElementById('addsave').disabled = !(addChosen && stillThere); // selection gone? disable until re-picked
}
document.getElementById('addbtn').onclick = function () {
  document.getElementById('addpanel').style.display = '';
  this.disabled = true;
  loadDiscover();
  startAddPoll();
};
document.getElementById('addcancel').onclick = function () {
  stopAddPoll();
  document.getElementById('addpanel').style.display = 'none';
  document.getElementById('addbtn').disabled = false;
  document.getElementById('adderr').textContent = '';
  addChosen = null; addChosenId = null;
};
document.getElementById('addrescan').onclick = async function () {
  if (!confirm('Rescan restarts the audio engine and briefly interrupts playback. Continue?')) return;
  var st = document.getElementById('rescanstatus');
  this.disabled = true;
  st.textContent = 'Rescanning — restarting engine (briefly interrupts playback)…';
  try {
    var response = await fetch('api/rescan', { method:'POST' });
    if (response.ok && (await response.json()).ok === true) {
      st.textContent = 'Rescan accepted. The audio engine is restarting.';
    } else if (response.ok) {
      st.textContent = 'Rescan outcome unknown. Check the Speakers log.';
    } else {
      var status = ' (HTTP ' + response.status + '). ';
      st.textContent = 'Rescan outcome unknown' + status + 'Check the Speakers log.';
      if (response.status === 409 || response.status === 503) {
        var reason = await response.text().catch(function () { return ''; });
        if (response.status === 409 && reason.trim() === 'original attention restoration pending') {
          st.textContent = 'Rescan blocked' + status + 'Waiting for the original volume to be restored.';
        } else if (response.status === 503 && reason.trim() === 'engine not running') {
          st.textContent = 'Rescan unavailable' + status + 'The audio engine is not running.';
        } else if (response.status === 503 && reason.trim() === 'no speaker yet') {
          st.textContent = 'Rescan unavailable' + status + 'No primary speaker is configured.';
        }
      }
    }
  } catch (e) {
    st.textContent = 'Rescan outcome unknown. Check the Speakers log.';
  }
  var btn = this;
  setTimeout(function () { btn.disabled = false; }, 8000); // OwnTone needs a few seconds; the auto-poll repopulates the list
};
document.getElementById('addsave').onclick = async function () {
  if (addChosen === null) return;
  this.disabled = true;
  document.getElementById('adderr').textContent = '';
  try {
    var r = await fetch('api/rooms', { method:'POST', headers:{'Content-Type':'application/json'}, body: JSON.stringify({ homepod_name: addChosen, homepod_id: addChosenId || '' }) });
    if (!r.ok) { document.getElementById('adderr').textContent = await r.text(); this.disabled = false; return; }
  } catch (e) { document.getElementById('adderr').textContent = 'Could not add the speaker.'; this.disabled = false; return; }
  stopAddPoll();
  addChosen = null; addChosenId = null;
  document.getElementById('addpanel').style.display = 'none';
  document.getElementById('addbtn').disabled = false;
  await loadRooms();
};

// --- Primary speaker (room 0) picker — back-compat /api/state ---
async function load() {
  var list = document.getElementById('hppicker');
  if (!list) return; // primary card's settings drawer is closed — nothing to fill
  var s;
  try { s = await (await fetch('api/state', {cache:'no-store'})).json(); }
  catch (e) { return; }
  list = document.getElementById('hppicker'); // re-resolve: a refresh may have rebuilt the drawer
  if (!list) return;
  list.innerHTML = '';
  var msg = document.getElementById('hpmsg');
  if (!s.owntone_up) { if (msg) msg.textContent = 'Audio engine starting…'; return; }
  if (!s.devices.length) { if (msg) msg.textContent = 'Scanning the network for HomePods…'; return; }
  if (msg && !msg.textContent) msg.textContent = s.devices.length + ' AirPlay device(s) found — pick one to switch.';
  var current = (chosen !== null) ? chosen : s.saved;
  s.devices.forEach(function (d) {
    var row = document.createElement('label');
    row.className = 'row' + (d.selected ? ' active' : '');
    var rb = document.createElement('input');
    rb.type = 'radio'; rb.name = 'hp'; rb.value = d.name;
    if (d.name === current) rb.checked = true;
    rb.onchange = function () { // pick selects only — apply via "Save HomePod" (avoids a restart per tap)
      chosen = d.name;
      var sv = document.getElementById('hpsave'); if (sv) sv.disabled = false;
      var m = document.getElementById('hpmsg'); if (m) m.textContent = 'Press "Save HomePod" to switch to ' + d.name + '.';
    };
    var nm = document.createElement('span'); nm.className = 'name'; nm.textContent = d.name;
    row.appendChild(rb); row.appendChild(nm);
    if (d.needs_auth) { var b = document.createElement('span'); b.className = 'pill plain pill-auth'; b.textContent = 'needs verification'; row.appendChild(b); }
    if (d.selected) { var p = document.createElement('span'); p.className = 'pill plain pill-playing'; p.textContent = 'selected'; row.appendChild(p); }
    list.appendChild(row);
  });
  // If the user already picked a HomePod (pending Save), keep the Save button enabled across refreshes.
  if (chosen !== null) { var sv = document.getElementById('hpsave'); if (sv) sv.disabled = false; }
}
function tick() {
  // While the primary's ⚙ Settings drawer is open, DON'T rebuild the whole card list — that nukes the
  // open drawer + resets the "Save HomePod" button to disabled mid-interaction (so a pick never saves).
  // Just refresh the HomePod picker in place. Full rebuild resumes once the drawer is closed.
  if (r0SettingsOpen) { load(); return; }
  loadRooms().then(load); // build rooms first so #hppicker exists before load() fills it
}
tick();
setInterval(tick, 5000);
</script>
</body>
</html>`

// Direct panel volume/output actions share the bridge's cold-recovery fence.
func custodyMutationBlocked(w http.ResponseWriter) bool {
	for _, owner := range supervisedAttentions() {
		if owner.att.custodyBlocked() {
			http.Error(w, "original attention restoration pending", http.StatusConflict)
			return true
		}
	}
	return false
}

func speakerRescanHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if custodyMutationBlocked(w) {
		return
	}
	pr := primaryRoom()
	if pr == nil {
		http.Error(w, "no speaker yet", http.StatusServiceUnavailable)
		return
	}
	rt := mgr.runtime(pr.ID)
	if rt == nil {
		http.Error(w, "engine not running", http.StatusServiceUnavailable)
		return
	}
	done, admitted := custodyMutationAdmission(w)
	if !admitted {
		return
	}
	defer done()
	log.Printf("rescan: retiring Native before replacing engines for room %s", pr.ID)
	if !rt.restartOT() {
		http.Error(w, "engine replacement incomplete or superseded; retirement unknown", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func speakerReleaseHandler(w http.ResponseWriter, r *http.Request) {
	manualReleaseHandler(w, r)
}

func speakerSelectHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Name string `json:"name"`
		Room string `json:"room"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	name := strings.TrimSpace(body.Name)
	rm := primaryRoom()
	if body.Room != "" {
		rm = roomByID(body.Room)
	}
	if rm == nil {
		http.Error(w, "no such room", http.StatusNotFound)
		return
	}
	if custodyMutationBlocked(w) {
		return
	}
	// Capture the chosen output's live id (the stable binding) alongside its name, so a later
	// Apple-Home rename can't break the match. Apply immediately for instant feedback; the
	// selection tick also keeps it locked + heals drift.
	homepodID := ""
	if name != "" {
		if devs, _ := fetchOutputsFrom(rm.OwnTone); devs != nil {
			for _, d := range devs {
				if strings.EqualFold(d.Name, name) {
					homepodID = d.ID
					break
				}
			}
		}
	}
	done, admitted := custodyMutationAdmission(w)
	if !admitted {
		return
	}
	defer done()
	if homepodID != "" {
		selectOnOwntoneAt(rm.OwnTone, homepodID)
	}
	// Persist the chosen HomePod (id+name) on the room + keep legacy selected_output.json for r0.
	store.setHomePodBinding(rm.ID, homepodID, name)
	if rm.ID == "r0" {
		_ = writeSaved(name)
	}
	rm.HomepodName = name
	rm.HomepodID = homepodID
	// Picking a HomePod auto-names the speaker after it — the panel owns naming. The legacy
	// speaker_name option no longer overrides an explicit pick (it was only the migration seed);
	// only a user Rename (NameManual) pins a custom name. Rewrite device_name + restart this room.
	if name != "" && !rm.NameManual && setGLDeviceName(rm, name) {
		store.setName(rm.ID, name)
		rm.Name = name
		log.Printf("name-forward: room %s -> %q (restarting go-librespot)", rm.ID, name)
		if rt := mgr.runtime(rm.ID); rt != nil {
			go rt.restartGL()
		}
	}
	log.Printf("selection saved: room=%s %q", rm.ID, name)
	writeJSON(w, map[string]bool{"ok": true})
}

func speakerTestHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if custodyMutationBlocked(w) {
		return
	}
	var body struct {
		Room string `json:"room"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	rm := primaryRoom()
	if body.Room != "" {
		rm = roomByID(body.Room)
	}
	if rm == nil {
		http.Error(w, "no such room", http.StatusNotFound)
		return
	}
	devs, _ := fetchOutputsFrom(rm.OwnTone)
	// Resolve the target: the room's HomePod, then the first discovered device — and report the
	// NAME back so the user can see exactly which HomePod the tone went to.
	want := rm.HomepodName
	target, targetName := "", ""
	for _, d := range devs {
		if want != "" && strings.EqualFold(d.Name, want) {
			target, targetName = d.ID, d.Name
			break
		}
	}
	if target == "" && len(devs) > 0 {
		target, targetName = devs[0].ID, devs[0].Name // fall back to the first discovered device
	}
	done, admitted := custodyMutationAdmission(w)
	if !admitted {
		return
	}
	transfer := false
	defer func() {
		if !transfer {
			done()
		}
	}()
	if target != "" {
		selectOnOwntoneAt(rm.OwnTone, target)
		setOwntoneOutputVolume(rm.OwnTone, target, 13) // gentle, on the specific HomePod
	}
	// Also nudge go-librespot down so the reconciler can't bump the test up to a louder level.
	setLibrespotVolumePctOwned(rm.Librespot, 13)
	transfer = true
	go func() { defer done(); playTestTone(rm.Pipe, toneFor(rm.ID)) }()
	log.Printf("test tone requested (room=%s target=%q id=%q)", rm.ID, targetName, target)
	writeJSON(w, map[string]any{"ok": true, "requested": true, "target": targetName})
}
