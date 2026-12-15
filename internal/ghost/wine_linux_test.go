//go:build linux

package ghost

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseLutrisPrefixes(t *testing.T) {
	yaml := `
game:
  exe: /home/me/Games/eve-frontier/drive_c/users/me/AppData/Local/eve-frontier/EVE Frontier.exe
  prefix: /home/me/Games/eve-frontier
script:
  game:
    prefix: $GAMEDIR
  installer:
  - task:
      prefix: "~/Games/eve-frontier-alt"
  - task:
      prefix: '/home/me/Games/eve-frontier'
`
	got := parseLutrisPrefixes(yaml, "/home/me")
	if len(got) != 2 {
		t.Fatalf("got %d prefixes (%v), want 2", len(got), got)
	}
	if got[0] != "/home/me/Games/eve-frontier" || got[1] != "/home/me/Games/eve-frontier-alt" {
		t.Fatalf("unexpected prefixes: %v", got)
	}
}

func TestDiscoverLutrisPrefixesPrioritizesFrontier(t *testing.T) {
	home := t.TempDir()
	lutrisDir := filepath.Join(home, ".local", "share", "lutris", "games")
	if err := os.MkdirAll(lutrisDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lutrisDir, "aaa-other-game.yml"), []byte("game:\n  prefix: /games/other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lutrisDir, "eve-frontier-140.yml"), []byte("game:\n  prefix: /games/eve-frontier\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := discoverLutrisPrefixes(home)
	if len(got) != 2 || got[0] != "/games/eve-frontier" || got[1] != "/games/other" {
		t.Fatalf("discoverLutrisPrefixes = %v, want frontier first", got)
	}
}

func TestDetectRunningWineRuntimeFromProc(t *testing.T) {
	root := t.TempDir()

	// Create fake prefix with Proton-style `pfx -> .` symlink.
	prefixDir := filepath.Join(root, "Games", "eve-frontier")
	if err := os.MkdirAll(prefixDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pfxLink := filepath.Join(prefixDir, "pfx")
	if err := os.Symlink(".", pfxLink); err != nil {
		t.Fatal(err)
	}

	// Create fake GE-Proton bin dir with wineserver and wine binaries.
	protonDir := filepath.Join(root, "GE-Proton11-19-x86_64")
	protonBin := filepath.Join(protonDir, "files", "bin")
	if err := os.MkdirAll(protonBin, 0o755); err != nil {
		t.Fatal(err)
	}
	wineServerBin := filepath.Join(protonBin, "wineserver")
	wineBin := filepath.Join(protonBin, "wine")
	if err := os.WriteFile(wineServerBin, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wineBin, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Create fake /proc with a wineserver PID and an exefile.exe PID.
	procDir := filepath.Join(root, "proc")
	srvPid := filepath.Join(procDir, "1001")
	gamePid := filepath.Join(procDir, "1002")
	if err := os.MkdirAll(srvPid, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gamePid, 0o755); err != nil {
		t.Fatal(err)
	}

	envPayload := []byte(
		"WINEPREFIX=" + pfxLink + "/\x00" +
			"PROTONPATH=" + protonDir + "\x00" +
			"WINEESYNC=1\x00WINEFSYNC=1\x00WINENTSYNC=1\x00",
	)
	if err := os.WriteFile(filepath.Join(srvPid, "comm"), []byte("wineserver\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(wineServerBin, filepath.Join(srvPid, "exe")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srvPid, "environ"), envPayload, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(gamePid, "comm"), []byte("exefile.exe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gamePid, "cmdline"), []byte(`C:\CCP\EVE Frontier\stillness\bin64\exefile.exe`+"\x00/noconsole\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gamePid, "environ"), envPayload, 0o644); err != nil {
		t.Fatal(err)
	}

	rt := detectRunningWineRuntimeFromProc(procDir, prefixDir)
	if rt.WineBin != wineBin {
		t.Fatalf("WineBin = %q, want %q", rt.WineBin, wineBin)
	}
	if rt.WinePrefix != pfxLink+"/" {
		t.Fatalf("WinePrefix = %q, want %q", rt.WinePrefix, pfxLink+"/")
	}
	if len(rt.ExtraEnv) != 3 {
		t.Fatalf("ExtraEnv = %v, want 3 sync vars", rt.ExtraEnv)
	}
}
