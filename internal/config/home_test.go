package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHomeMakesRelativePathAbsolute(t *testing.T) {
	t.Chdir(t.TempDir())
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(homeEnv, "./data")
	got, err := Home()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(wd, "data"); got != want {
		t.Fatalf("Home() = %q, want %q", got, want)
	}
}
