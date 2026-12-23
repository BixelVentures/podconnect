package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

// Put PodConnect Control, the integration this image carries, into Home Assistant's custom_components.
//
// The add-on and its integration are one release: updating the add-on is the only step. The routine runs
// beside the manager at every start, in its own process ("podconnect-manager integration"), so it can never
// delay or stop the music. It touches nothing but custom_components/podconnect and its own work folder, swaps
// in only a complete copy that has been read back, keeps a newer integration, and never restarts Home
// Assistant: it asks for that in a normal notification.
//
// PodVoice has the same routine in Python (podvoice/gatekeeper/integration_install.py).

const (
	integrationDomain = "podconnect"
	integrationBundle = "/integration/podconnect"
	integrationConfig = "/homeassistant"
	integrationMarker = "/data/integration-restart-needed"
	// On the same file system as custom_components, but outside it: Home Assistant loads every folder in there.
	integrationWork      = ".podconnect-integration"
	integrationNotifyURL = "http://supervisor/core/api/services/persistent_notification/create"
	// Home Assistant may be starting too: ask for about 15 minutes.
	integrationNotifyAttempts = 45
	integrationNotifyPause    = 20 * time.Second
	renameExchange            = 2
)

var (
	integrationVersion = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)
	renameat2Numbers   = map[string]uintptr{"arm64": 276, "amd64": 316}

	// The file operations, replaceable so a test can fail or stop at each of them.
	integrationCopyFile = copyIntegrationFile
	integrationRename   = os.Rename
	integrationExchange = exchangeFolders
	integrationRemove   = os.RemoveAll
)

type integrationResult struct {
	outcome  string // installed, updated, current, newer_kept or no_config
	version  string
	previous string
}

// integrationFiles lists every file except the bytecode Home Assistant writes while it runs.
func integrationFiles(folder string) ([]string, error) {
	var names []string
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
		name, err := filepath.Rel(folder, path)
		names = append(names, name)
		return err
	})
	return names, err
}

func integrationDigest(folder string) (string, error) {
	names, err := integrationFiles(folder)
	if err != nil {
		return "", err
	}
	total := sha256.New()
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(total, "%s\x00%x", name, sha256.Sum256(data))
	}
	return fmt.Sprintf("%x", total.Sum(nil)), nil
}

// integrationManifest is empty when the manifest is missing or damaged.
func integrationManifest(folder string) (domain, version string) {
	var manifest struct {
		Domain  string `json:"domain"`
		Version string `json:"version"`
	}
	data, err := os.ReadFile(filepath.Join(folder, "manifest.json"))
	if err != nil || json.Unmarshal(data, &manifest) != nil {
		return "", ""
	}
	return manifest.Domain, manifest.Version
}

// newerIntegration compares versions as numbers; an unreadable version is never newer.
func newerIntegration(one, other string) bool {
	a, b := integrationVersion.FindStringSubmatch(one), integrationVersion.FindStringSubmatch(other)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

func checkIntegrationBundle(bundle string) (string, error) {
	domain, version := integrationManifest(bundle)
	_, err := os.Stat(filepath.Join(bundle, "__init__.py"))
	if domain != integrationDomain || !integrationVersion.MatchString(version) || err != nil {
		return "", errors.New("the image carries no complete integration")
	}
	return version, nil
}

// copyIntegrationFile flushes the file, so a power cut after the swap cannot leave an empty one.
func copyIntegrationFile(source, destination string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Sync(), file.Close())
}

func syncFolder(path string) error {
	folder, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}

func copyIntegration(bundle, folder string) error {
	names, err := integrationFiles(bundle)
	if err != nil {
		return err
	}
	folders := map[string]bool{folder: true}
	for _, name := range names {
		destination := filepath.Join(folder, name)
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return err
		}
		folders[filepath.Dir(destination)] = true
		if err := integrationCopyFile(filepath.Join(bundle, name), destination); err != nil {
			return err
		}
	}
	for path := range folders {
		if err := syncFolder(path); err != nil {
			return err
		}
	}
	return nil
}

// exchangeFolders swaps two folders in one step (Linux renameat2); false when the system cannot.
func exchangeFolders(one, other string) (bool, error) {
	number, known := renameat2Numbers[runtime.GOARCH]
	if !known || runtime.GOOS != "linux" {
		return false, nil
	}
	a, err := syscall.BytePtrFromString(one)
	if err != nil {
		return false, err
	}
	b, err := syscall.BytePtrFromString(other)
	if err != nil {
		return false, err
	}
	current := -100 // AT_FDCWD
	_, _, code := syscall.Syscall6(number, uintptr(current), uintptr(unsafe.Pointer(a)),
		uintptr(current), uintptr(unsafe.Pointer(b)), renameExchange, 0)
	switch code {
	case 0:
		return true, nil
	case syscall.ENOSYS, syscall.EINVAL, syscall.EPERM:
		return false, nil
	}
	return false, code
}

func swapIntegration(fresh, target, old string) error {
	if !integrationExists(target) {
		if err := integrationRename(fresh, target); err != nil {
			return err
		}
	} else if swapped, err := integrationExchange(fresh, target); err != nil {
		return err
	} else if !swapped {
		if err := integrationRename(target, old); err != nil {
			return err
		}
		if err := integrationRename(fresh, target); err != nil {
			return errors.Join(err, integrationRename(old, target))
		}
	}
	return syncFolder(filepath.Dir(target))
}

func integrationExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// installIntegration makes the home's integration the one in the bundle, or fails without having changed it.
func installIntegration(bundle, config string, beforeSwap func() error) (integrationResult, error) {
	version, err := checkIntegrationBundle(bundle)
	result := integrationResult{version: version}
	if err != nil {
		return result, err
	}
	if info, err := os.Stat(config); err != nil || !info.IsDir() {
		result.outcome = "no_config"
		return result, nil
	}
	target := filepath.Join(config, "custom_components", integrationDomain)
	work := filepath.Join(config, integrationWork)
	fresh, old := filepath.Join(work, "new"), filepath.Join(work, "old")
	if info, err := os.Lstat(target); err == nil && !info.IsDir() {
		return result, errors.New("the integration folder is a link or a file")
	}
	if !integrationExists(target) && integrationExists(old) {
		// The previous start stopped between two renames.
		if err := integrationRename(old, target); err != nil {
			return result, err
		}
	}
	if err := integrationRemove(work); err != nil {
		return result, err
	}
	source, err := integrationDigest(bundle)
	if err != nil {
		return result, err
	}
	result.outcome = "installed"
	if integrationExists(target) {
		result.outcome = "updated"
		domain, installed := integrationManifest(target)
		if domain != "" && domain != integrationDomain {
			return result, errors.New("the integration folder belongs to something else")
		}
		result.previous = installed
		if newerIntegration(installed, version) {
			result.outcome = "newer_kept"
			return result, nil
		}
		if present, err := integrationDigest(target); err != nil {
			return result, err
		} else if present == source {
			result.outcome = "current"
			return result, nil
		}
	}
	defer func() {
		if integrationExists(target) {
			integrationRemove(work)
		}
	}()
	if err := copyIntegration(bundle, fresh); err != nil {
		return result, err
	}
	if copied, err := integrationDigest(fresh); err != nil || copied != source {
		return result, errors.Join(errors.New("the copy does not match the image"), err)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return result, err
	}
	if err := beforeSwap(); err != nil {
		return result, err
	}
	return result, swapIntegration(fresh, target, old)
}

func integrationFailureReason(err error) string {
	switch {
	case errors.Is(err, syscall.ENOSPC):
		return "der ikke er plads nok på Home Assistant"
	case errors.Is(err, syscall.EROFS), errors.Is(err, fs.ErrPermission):
		return "mappen ikke kan skrives"
	}
	return "filerne ikke kunne kopieres helt"
}

// notifyHome creates the notification; the same id replaces an earlier one, and a restart clears it.
func notifyHome(id, title, message string) bool {
	body, _ := json.Marshal(map[string]string{"notification_id": id, "title": title, "message": message})
	request, err := http.NewRequest(http.MethodPost, integrationNotifyURL, bytes.NewReader(body))
	if err != nil {
		return false
	}
	request.Header.Set("Authorization", "Bearer "+os.Getenv("SUPERVISOR_TOKEN"))
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return false
	}
	response.Body.Close()
	return response.StatusCode == http.StatusOK
}

// runIntegrationInstall installs, then tells the owner. The marker survives a stop before the notice got through.
func runIntegrationInstall(bundle, config, marker string, notify func(id, title, message string) bool,
	sleep func(time.Duration)) {
	result, err := installIntegration(bundle, config, func() error { return os.WriteFile(marker, nil, 0o644) })
	notice := [3]string{
		"podconnect_genstart",
		"PodConnect er opdateret",
		"Genstart Home Assistant for at færdiggøre opdateringen: [Indstillinger → System](/config/system) → " +
			"tænd/sluk-ikonet øverst til højre → Genstart Home Assistant.",
	}
	if err != nil {
		os.Remove(marker)
		log.Printf("integration not installed: %v", err)
		notice = [3]string{
			"podconnect_installation",
			"PodConnect er kun delvist opdateret",
			"Delen inde i Home Assistant kunne ikke opdateres, fordi " + integrationFailureReason(err) +
				". Den hidtidige version kører videre. Genstart PodConnect Speakers for at prøve igen.",
		}
	} else {
		log.Printf("integration %s: %s (before: %q)", result.version, result.outcome, result.previous)
		if result.outcome == "newer_kept" || result.outcome == "no_config" {
			os.Remove(marker)
		}
		if !integrationExists(marker) {
			return
		}
	}
	for attempt := 0; attempt < integrationNotifyAttempts; attempt++ {
		if attempt > 0 {
			sleep(integrationNotifyPause)
		}
		if notify(notice[0], notice[1], notice[2]) {
			os.Remove(marker)
			return
		}
	}
	log.Printf("Home Assistant could not be told: %s", notice[2])
}

// integrationCommand runs "podconnect-manager integration [check]" and reports whether it was asked for.
func integrationCommand(arguments []string) bool {
	if len(arguments) == 0 || arguments[0] != "integration" {
		return false
	}
	if len(arguments) > 1 && arguments[1] == "check" {
		version, err := checkIntegrationBundle(integrationBundle)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(version)
		return true
	}
	runIntegrationInstall(integrationBundle, integrationConfig, integrationMarker, notifyHome, time.Sleep)
	return true
}
