package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestConfiguredPorts(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, ".devcontainer", "user", "devcontainer.json")
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, ".devcontainer", "devenv.yaml")
	if err := os.WriteFile(source, []byte("forwardPorts: [8080, 3000, '8000:8001']\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := configuredPorts(config); !slices.Equal(got, []string{"3000", "8000:8001", "8080"}) {
		t.Fatalf("ungenerated project ports = %v", got)
	}
	if err := os.WriteFile(config, []byte(`{"forwardPorts":[8080,"8000:8001",3000,8080,0,65536,1.5,"bad","80:0"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := configuredPorts(config); !slices.Equal(got, []string{"3000", "8000:8001", "8080"}) {
		t.Fatalf("generated config ports = %v", got)
	}
}
