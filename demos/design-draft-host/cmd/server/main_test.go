package main

import (
	"os"
	"strings"
	"testing"
)

func TestParseLoopbackAccepts(t *testing.T) {
	got, err := parseLoopback("127.0.0.1:8791")
	if err != nil || got != "127.0.0.1:8791" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestParseLoopbackRefuses(t *testing.T) {
	for _, addr := range []string{
		"", "8791", ":8791", "0.0.0.0:8791", "[::1]:8791", "::1", "[::]:8791", "localhost:8791",
		"10.0.0.5:8791", "192.168.1.2:8791", "127.0.0.2:8791", "127.0.0.1", "127.0.0.1:", "127.0.0.1:0",
		"127.0.0.1:70000", "127.0.0.1:abc", "[::ffff:127.0.0.1]:8791", "example.com:8791", "127.0.0.1:8791:1",
	} {
		if got, err := parseLoopback(addr); err == nil {
			t.Errorf("parseLoopback(%q) = %q, want an error", addr, got)
		}
	}
}

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadConfigDefaults(t *testing.T) {
	c, err := loadConfig(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != "data" || c.AdminAddr != "127.0.0.1:8791" || c.ViewAddr != "127.0.0.1:8792" {
		t.Fatalf("defaults = %+v", c)
	}
}

func TestLoadConfigReadsEnvironment(t *testing.T) {
	c, err := loadConfig(env(map[string]string{
		"DDH_DATA_DIR": "/somewhere", "DDH_ADMIN_ADDR": "127.0.0.1:9001", "DDH_VIEW_ADDR": "127.0.0.1:9002",
	}))
	if err != nil || c.DataDir != "/somewhere" || c.AdminAddr != "127.0.0.1:9001" || c.ViewAddr != "127.0.0.1:9002" {
		t.Fatalf("config = %+v, %v", c, err)
	}
}

func TestLoadConfigRefusesNonLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8791", "[::1]:8791", "10.1.2.3:8791", "localhost:8791", ":8791"} {
		_, err := loadConfig(env(map[string]string{"DDH_ADMIN_ADDR": addr}))
		if err == nil || !strings.Contains(err.Error(), "DDH_ADMIN_ADDR") {
			t.Errorf("admin %q: err = %v, want a refusal that names DDH_ADMIN_ADDR", addr, err)
		}
		_, err = loadConfig(env(map[string]string{"DDH_VIEW_ADDR": addr}))
		if err == nil || !strings.Contains(err.Error(), "DDH_VIEW_ADDR") {
			t.Errorf("view %q: err = %v, want a refusal that names DDH_VIEW_ADDR", addr, err)
		}
	}
	if _, err := loadConfig(env(map[string]string{"DDH_ADMIN_ADDR": "127.0.0.1:9000", "DDH_VIEW_ADDR": "127.0.0.1:9000"})); err == nil {
		t.Error("equal admin and view addresses were accepted")
	}
}

// A refused address stops run before it opens the data folder or listens.
func TestRunRefusesBeforeTouchingData(t *testing.T) {
	dir := t.TempDir() + "/data"
	t.Setenv("DDH_DATA_DIR", dir)
	t.Setenv("DDH_ADMIN_ADDR", "0.0.0.0:8791")
	if err := run(nil); err == nil {
		t.Fatal("run accepted 0.0.0.0")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("run created the data folder before it refused the address")
	}
}
