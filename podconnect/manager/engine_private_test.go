package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

// The engine's own API has no password and hands out the family's Spotify login (POST /token), and the add-on shares
// the house's network. Only this add-on may reach it.
func TestTheEngineAnswersOnlyThisAddOn(t *testing.T) {
	free, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	dir := t.TempDir()
	room := &Room{ID: "r1", Idx: 1, Name: "Stue", ConfigDir: dir, GLPort: port,
		Librespot: fmt.Sprintf("http://localhost:%d", port), OwnTone: "http://localhost:3689"}
	if err := renderGLConfig(room); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join(dir, "config.yml"))
	if err != nil {
		t.Fatal(err)
	}
	server := regexp.MustCompile(`(?m)^server:\n  enabled: true\n  address: (\S+)\n  port: (\d+)$`).FindSubmatch(config)
	if server == nil {
		t.Fatalf("no server in the engine's config:\n%s", config)
	}
	// go-librespot listens exactly like this (daemon/api_server.go, NewApiServer).
	listener, err := net.Listen("tcp", fmt.Sprintf("%s:%s", server[1], server[2]))
	if err != nil {
		t.Fatal(err)
	}
	engine := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"username":"someone","stopped":true}`)
	}))
	engine.Listener.Close()
	engine.Listener = listener
	engine.Start()
	defer engine.Close()

	if status, ok := readEngineStatus(room.Librespot); !ok || status.Username != "someone" {
		t.Error("the add-on itself can no longer reach the engine")
	}
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	tried := 0
	for _, address := range addresses {
		ip, ok := address.(*net.IPNet)
		if !ok || ip.IP.IsLoopback() || ip.IP.To4() == nil {
			continue
		}
		tried++
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", ip.IP, port), time.Second)
		if err == nil {
			conn.Close()
			t.Error("the engine answers on the house's network")
		}
	}
	if tried == 0 {
		t.Skip("this machine has no network address to try")
	}
}
