package main

// Stale START journal retirement before Spotify's OwnTone starts.
//
// Green 9-10 Dec: the HomePod was silent while everything reported playing.
// OwnTone keeps a durable START journal (native_start_guard_v1) for the Native
// writer a bound START admitted. When OwnTone boots with a journal that was
// never retired (the add-on restart came while the room's route was stuck, so
// Native's shutdown retirement was refused), it enters startup quarantine: the
// START emission gate stays closed and the START owner latch is set
// (outputs_start_journal.inc.c start_journal_startup). Every ordinary play then
// drains the FIFO, OwnTone reports "play" and its clock advances, but
// outputs_write() and the AirPlay emission fence drop every packet, and each
// bound command answers 409 (alias_conflict). OwnTone itself lifts the
// quarantine only once it proves the recorded Native retired, and that proof
// requires the same PID namespace (start_old_process_retired): after an add-on
// restart the container, and with it the namespace, is new, so the proof never
// comes and the room stays silent until the journal is retired by hand.
//
// The journal guards against one thing: the recorded Native process still
// writing into the FIFO. Once that exact process (boot id, pid, start ticks) is
// gone and OwnTone itself is down, the record proves nothing any more. Removing
// it before OwnTone starts gives OwnTone the same clean state as a first boot.
// A record whose Native is still alive (an OwnTone-only crash) is kept, so the
// quarantine still protects a live writer. Manual release journals are kept.
import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// sqliteQuery runs one read statement and returns its rows ('|' separated).
// Replaced in tests.
var sqliteQuery = func(ctx context.Context, db, statement string) (string, error) {
	out, err := exec.CommandContext(ctx, "sqlite3", "-batch", "-noheader", "-separator", "|", db, statement).Output()
	return string(out), err
}

// Process evidence, replaced in tests.
var (
	currentBootID  = func() string { return readTrimmed("/proc/sys/kernel/random/boot_id") }
	procStartTicks = readProcStartTicks
)

var startJournalToken = regexp.MustCompile(`^[0-9a-f]{32}$`)

// startJournalSchemas are the journal kinds a Native START or move writes.
var startJournalSchemas = []string{
	`{"schema":"podconnect.output_start_journal.v1"`,
	`{"schema":"podconnect.output_move_journal.v1"`,
}

// retireStaleStartJournal removes the room's START journal when its Native
// process has exited. It must only run while the room's OwnTone is down.
// It reports whether a record was removed.
func retireStaleStartJournal(room *Room) bool {
	if room == nil || room.OwnDir == "" {
		return false
	}
	db := filepath.Join(room.OwnDir, "songs3.db")
	if info, err := os.Stat(db); err != nil || !info.Mode().IsRegular() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := sqliteQuery(ctx, db, "SELECT token,boot_id,pid,start_ticks,substr(payload,1,64) FROM native_start_guard_v1 WHERE singleton=1;")
	if err != nil {
		return false // no table yet, or unreadable: OwnTone decides as before
	}
	row := strings.TrimSpace(rows)
	if row == "" {
		return false
	}
	fields := strings.SplitN(row, "|", 5)
	if len(fields) != 5 || !startJournalToken.MatchString(fields[0]) {
		return false
	}
	token, boot, head := fields[0], fields[1], fields[4]
	kind := ""
	for _, prefix := range startJournalSchemas {
		if strings.HasPrefix(head, prefix) {
			kind = prefix
		}
	}
	if kind == "" {
		return false // a manual release (or unknown) record stays
	}
	pid, errPID := strconv.Atoi(fields[2])
	ticks, errTicks := strconv.ParseUint(fields[3], 10, 64)
	if errPID != nil || errTicks != nil || pid <= 0 {
		return false
	}
	if !nativeProcessRetired(boot, pid, ticks) {
		return false // its Native still runs: the quarantine protects that writer
	}
	if err := sqliteCommand(ctx, db, "DELETE FROM native_start_guard_v1 WHERE singleton=1 AND token='"+token+"';"); err != nil {
		log.Printf("rooms[%s]: stale START journal could not be retired: %v", room.ID, err)
		return false
	}
	log.Printf("rooms[%s]: retired a stale START journal (token %s…) of an exited Spotify engine before OwnTone start", room.ID, token[:8])
	return true
}

// nativeProcessRetired mirrors OwnTone's start_old_process_retired: another
// boot, a vanished pid or a pid reused by another process.
func nativeProcessRetired(boot string, pid int, ticks uint64) bool {
	current := currentBootID()
	if current == "" {
		return false // no evidence: keep the record
	}
	if boot != current {
		return true
	}
	actual, alive, known := procStartTicks(pid)
	if !known {
		return false
	}
	return !alive || actual != ticks
}

// readProcStartTicks returns field 22 (starttime) of /proc/<pid>/stat:
// alive=false when the process is gone, known=false when it cannot be told.
func readProcStartTicks(pid int) (ticks uint64, alive, known bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		if os.IsNotExist(err) {
			return 0, false, true
		}
		return 0, false, false
	}
	text := string(raw)
	end := strings.LastIndexByte(text, ')')
	if end < 0 {
		return 0, true, false
	}
	// After "pid (comm)", fields[0] is field 3 (state); starttime is field 22.
	fields := strings.Fields(text[end+1:])
	if len(fields) < 20 {
		return 0, true, false
	}
	v, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, true, false
	}
	return v, true, true
}

func readTrimmed(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
