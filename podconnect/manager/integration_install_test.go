package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Every test runs the real routine with the real integration against a temporary config folder.

const integrationSource = "../../custom_components/podconnect"

func integrationTree(t *testing.T, folder string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "__pycache__" {
				return filepath.SkipDir
			}
			return nil
		}
		data, err := os.ReadFile(path)
		name, _ := filepath.Rel(folder, path)
		files[name] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func putFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setIntegrationVersion(t *testing.T, folder, version string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(folder, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["version"] = version
	data, _ = json.Marshal(manifest)
	putFile(t, filepath.Join(folder, "manifest.json"), string(data))
}

func integrationHome(t *testing.T) (bundle, config, target string) {
	t.Helper()
	root := t.TempDir()
	bundle, config = filepath.Join(root, "image"), filepath.Join(root, "homeassistant")
	for name, text := range integrationTree(t, integrationSource) {
		putFile(t, filepath.Join(bundle, name), text)
	}
	setIntegrationVersion(t, bundle, "0.11.0")
	putFile(t, filepath.Join(config, "configuration.yaml"), "default_config:\n")
	putFile(t, filepath.Join(config, "custom_components/hacs/manifest.json"), `{"domain": "hacs"}`)
	return bundle, config, filepath.Join(config, "custom_components", "podconnect")
}

func putOldIntegration(t *testing.T, bundle, target, version string) map[string]string {
	t.Helper()
	for name, text := range integrationTree(t, bundle) {
		putFile(t, filepath.Join(target, name), text)
	}
	setIntegrationVersion(t, target, version)
	putFile(t, filepath.Join(target, "retired.py"), "OLD = True\n")
	putFile(t, filepath.Join(target, "__pycache__/api.cpython-314.pyc"), "x")
	return integrationTree(t, target)
}

// Nothing but our own folder may ever change, and no work folder stays behind.
func integrationNeighboursUntouched(t *testing.T, config string) {
	t.Helper()
	names := []string{}
	entries, _ := os.ReadDir(config)
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !reflect.DeepEqual(names, []string{"configuration.yaml", "custom_components"}) {
		t.Fatalf("config folder holds %v", names)
	}
	data, _ := os.ReadFile(filepath.Join(config, "custom_components/hacs/manifest.json"))
	if string(data) != `{"domain": "hacs"}` {
		t.Fatal("another integration was changed")
	}
}

func sameIntegration(t *testing.T, got, want map[string]string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("folder holds %d files, want %d identical ones", len(got), len(want))
	}
}

func integrationOutcome(t *testing.T, bundle, config, outcome, previous string) {
	t.Helper()
	result, err := installIntegration(bundle, config, func() error { return nil })
	if err != nil || result.outcome != outcome || result.previous != previous {
		t.Fatalf("got %+v (%v), want %s from %q", result, err, outcome, previous)
	}
}

func TestIntegrationInstalledWhereThereWasNone(t *testing.T) {
	bundle, config, target := integrationHome(t)
	integrationOutcome(t, bundle, config, "installed", "")
	sameIntegration(t, integrationTree(t, target), integrationTree(t, bundle))
	integrationNeighboursUntouched(t, config)
}

func TestIntegrationOlderCopyReplacedWholeThenLeftAlone(t *testing.T) {
	bundle, config, target := integrationHome(t)
	putOldIntegration(t, bundle, target, "0.10.68")
	integrationOutcome(t, bundle, config, "updated", "0.10.68")
	sameIntegration(t, integrationTree(t, target), integrationTree(t, bundle)) // retired.py is gone
	putFile(t, filepath.Join(target, "__pycache__/api.cpython-314.pyc"), "x")  // written by Home Assistant
	before, _ := os.Stat(target)
	integrationOutcome(t, bundle, config, "current", "0.11.0")
	if after, _ := os.Stat(target); !os.SameFile(before, after) {
		t.Fatal("a current integration was replaced")
	}
	integrationNeighboursUntouched(t, config)
}

func TestIntegrationNewerCopyNeverDowngraded(t *testing.T) {
	bundle, config, target := integrationHome(t)
	before := putOldIntegration(t, bundle, target, "0.11.1")
	integrationOutcome(t, bundle, config, "newer_kept", "0.11.1")
	setIntegrationVersion(t, target, "0.100.0") // numbers, not letters
	before["manifest.json"] = integrationTree(t, target)["manifest.json"]
	integrationOutcome(t, bundle, config, "newer_kept", "0.100.0")
	sameIntegration(t, integrationTree(t, target), before)
}

func TestIntegrationDamagedCopyRepaired(t *testing.T) {
	damages := map[string]func(t *testing.T, target string){
		"truncated":   func(t *testing.T, target string) { putFile(t, filepath.Join(target, "api.py"), "") },
		"missing":     func(t *testing.T, target string) { os.Remove(filepath.Join(target, "api.py")) },
		"bad json":    func(t *testing.T, target string) { putFile(t, filepath.Join(target, "manifest.json"), "{") },
		"no manifest": func(t *testing.T, target string) { os.Remove(filepath.Join(target, "manifest.json")) },
	}
	for name, damage := range damages {
		t.Run(name, func(t *testing.T) {
			bundle, config, target := integrationHome(t)
			integrationOutcome(t, bundle, config, "installed", "")
			damage(t, target)
			result, err := installIntegration(bundle, config, func() error { return nil })
			if err != nil || result.outcome != "updated" {
				t.Fatalf("got %+v (%v)", result, err)
			}
			sameIntegration(t, integrationTree(t, target), integrationTree(t, bundle))
		})
	}
}

func TestIntegrationForeignFolderAndLinkNeverReplaced(t *testing.T) {
	bundle, config, target := integrationHome(t)
	putFile(t, filepath.Join(target, "manifest.json"), `{"domain": "other", "version": "0.0.1"}`)
	if _, err := installIntegration(bundle, config, func() error { return nil }); err == nil {
		t.Fatal("a foreign folder was accepted")
	}
	if len(integrationTree(t, target)) != 1 {
		t.Fatal("a foreign folder was changed")
	}
	os.RemoveAll(target)
	checkout := filepath.Join(t.TempDir(), "checkout")
	putOldIntegration(t, bundle, checkout, "0.10.0")
	if err := os.Symlink(checkout, target); err != nil {
		t.Fatal(err)
	}
	if _, err := installIntegration(bundle, config, func() error { return nil }); err == nil {
		t.Fatal("a link was accepted")
	}
	if info, err := os.Lstat(target); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced")
	}
	integrationNeighboursUntouched(t, config)
}

func TestIntegrationWithoutMappedConfigFolder(t *testing.T) {
	bundle, config, _ := integrationHome(t)
	integrationOutcome(t, bundle, config+"-absent", "no_config", "")
	if _, err := os.Stat(config + "-absent"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a config folder was invented")
	}
}

func TestIntegrationFailuresKeepTheRunningCopy(t *testing.T) {
	short := func(source, destination string) error {
		data, err := os.ReadFile(source)
		if filepath.Base(source) == "api.py" {
			data = data[:len(data)-1]
		}
		return errors.Join(err, os.WriteFile(destination, data, 0o644))
	}
	failing := func(code syscall.Errno) func(string, string) error {
		copied := 0
		return func(source, destination string) error {
			if copied++; copied == 8 {
				return code
			}
			return copyIntegrationFile(source, destination)
		}
	}
	cases := map[string]func(t *testing.T, bundle string){
		"disk full":         func(*testing.T, string) { integrationCopyFile = failing(syscall.ENOSPC) },
		"read-only":         func(*testing.T, string) { integrationCopyFile = failing(syscall.EROFS) },
		"unfaithful copy":   func(*testing.T, string) { integrationCopyFile = short },
		"incomplete bundle": func(_ *testing.T, bundle string) { os.Remove(filepath.Join(bundle, "__init__.py")) },
		"no bundle version": func(t *testing.T, bundle string) { setIntegrationVersion(t, bundle, "") },
		"second rename": func(*testing.T, string) {
			integrationExchange = func(string, string) (bool, error) { return false, nil }
			integrationRename = func(source, destination string) error {
				if filepath.Base(source) == "new" {
					return syscall.EIO
				}
				return os.Rename(source, destination)
			}
		},
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			defer resetIntegrationSteps()
			bundle, config, target := integrationHome(t)
			before := putOldIntegration(t, bundle, target, "0.10.68")
			breakIt(t, bundle)
			if _, err := installIntegration(bundle, config, func() error { return nil }); err == nil {
				t.Fatal("the failure was not reported")
			}
			sameIntegration(t, integrationTree(t, target), before)
			integrationNeighboursUntouched(t, config)
		})
	}
}

func resetIntegrationSteps() {
	integrationCopyFile, integrationRename = copyIntegrationFile, os.Rename
	integrationExchange, integrationRemove = exchangeFolders, os.RemoveAll
}

// Runs in a process of its own and dies at one chosen step.
func TestIntegrationCrashHelper(t *testing.T) {
	bundle := os.Getenv("INTEGRATION_CRASH_BUNDLE")
	if bundle == "" {
		t.Skip("only for the crash test")
	}
	left, _ := strconv.Atoi(os.Getenv("INTEGRATION_CRASH_STEP"))
	step := func() {
		if left--; left == 0 {
			os.Exit(77)
		}
	}
	copied := 0
	integrationCopyFile = func(source, destination string) error {
		if copied++; copied == 1 || copied == 20 {
			step()
		}
		return copyIntegrationFile(source, destination)
	}
	integrationRename = func(source, destination string) error { step(); return os.Rename(source, destination) }
	integrationRemove = func(path string) error { step(); return os.RemoveAll(path) }
	integrationExchange = func(one, other string) (bool, error) {
		if os.Getenv("INTEGRATION_CRASH_EXCHANGE") == "false" {
			return false, nil
		}
		step()
		return exchangeFolders(one, other)
	}
	if _, err := installIntegration(bundle, os.Getenv("INTEGRATION_CRASH_CONFIG"), func() error { return nil }); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestIntegrationCrashAtAnyStepLeavesAWholeCopyAndNextStartFinishes(t *testing.T) {
	for _, exchange := range []string{"true", "false"} {
		crashed, finished := 0, false
		for step := 1; step < 40 && !finished; step++ {
			bundle, config, target := integrationHome(t)
			old := putOldIntegration(t, bundle, target, "0.10.68")
			helper := exec.Command(os.Args[0], "-test.run=^TestIntegrationCrashHelper$")
			helper.Env = append(os.Environ(), "INTEGRATION_CRASH_BUNDLE="+bundle, "INTEGRATION_CRASH_CONFIG="+config,
				"INTEGRATION_CRASH_STEP="+strconv.Itoa(step), "INTEGRATION_CRASH_EXCHANGE="+exchange)
			helper.Run()
			switch helper.ProcessState.ExitCode() {
			case 0:
				finished = true
				continue
			case 77:
				crashed++
			default:
				t.Fatalf("helper ended with %d", helper.ProcessState.ExitCode())
			}
			// Home Assistant may boot right now. The atomic exchange never leaves it without a whole copy;
			// without it only the instant between two renames does, and the next start repairs that.
			if _, err := os.Stat(target); err == nil {
				if got := integrationTree(t, target); !reflect.DeepEqual(got, old) {
					sameIntegration(t, got, integrationTree(t, bundle))
				}
			} else if exchange == "true" {
				t.Fatalf("no integration after a crash at step %d", step)
			} else {
				sameIntegration(t, integrationTree(t, filepath.Join(config, integrationWork, "old")), old)
			}
			if _, err := installIntegration(bundle, config, func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			sameIntegration(t, integrationTree(t, target), integrationTree(t, bundle))
			integrationNeighboursUntouched(t, config)
		}
		if crashed < 4 || !finished {
			t.Fatalf("exchange %s: %d crashes, finished %v", exchange, crashed, finished)
		}
	}
}

type integrationNotices struct {
	down   int
	sent   [][3]string
	waited int
}

func (n *integrationNotices) notify(id, title, message string) bool {
	if n.down > 0 {
		n.down--
		return false
	}
	n.sent = append(n.sent, [3]string{id, title, message})
	return true
}

func TestIntegrationUpdateAsksOnceForARestartInPlainDanish(t *testing.T) {
	bundle, config, target := integrationHome(t)
	putOldIntegration(t, bundle, target, "0.10.68")
	marker := filepath.Join(t.TempDir(), "restart")
	home := &integrationNotices{down: 3}
	run := func() {
		runIntegrationInstall(bundle, config, marker, home.notify, func(time.Duration) { home.waited++ })
	}
	run()
	run()
	if len(home.sent) != 1 || home.waited != 3 {
		t.Fatalf("notices %v after %d waits", home.sent, home.waited)
	}
	if home.sent[0][0] != "podconnect_genstart" ||
		!strings.Contains(home.sent[0][2], "Genstart Home Assistant for at færdiggøre opdateringen") {
		t.Fatalf("notice %v", home.sent[0])
	}
}

func TestIntegrationStopBeforeTheNoticeIsMadeUpAtNextStart(t *testing.T) {
	bundle, config, _ := integrationHome(t)
	marker := filepath.Join(t.TempDir(), "restart")
	func() {
		defer func() { recover() }()
		down := &integrationNotices{down: 9}
		runIntegrationInstall(bundle, config, marker, down.notify, func(time.Duration) { panic("stopped") })
	}()
	home := &integrationNotices{}
	runIntegrationInstall(bundle, config, marker, home.notify, func(time.Duration) {})
	if len(home.sent) != 1 || home.sent[0][0] != "podconnect_genstart" {
		t.Fatalf("notices %v", home.sent)
	}
}

func TestIntegrationFailureIsToldAndAsksForNoRestart(t *testing.T) {
	defer resetIntegrationSteps()
	bundle, config, target := integrationHome(t)
	putOldIntegration(t, bundle, target, "0.10.68")
	integrationCopyFile = func(string, string) error { return syscall.ENOSPC }
	marker := filepath.Join(t.TempDir(), "restart")
	home := &integrationNotices{}
	runIntegrationInstall(bundle, config, marker, home.notify, func(time.Duration) {})
	if len(home.sent) != 1 || home.sent[0][0] != "podconnect_installation" ||
		!strings.Contains(home.sent[0][2], "plads") || strings.Contains(home.sent[0][2], config) {
		t.Fatalf("notices %v", home.sent)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a failed update left a restart request")
	}
}
