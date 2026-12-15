package procwatch

import "testing"

func TestMatchesClientProcess(t *testing.T) {
	cases := []struct {
		comm    string
		cmdline string
		want    bool
	}{
		{"exefile.exe", "", true},
		{"Exefile.exe", "", true},
		{"wine64-preloader", `C:\CCP\EVE Frontier\stillness\bin64\exefile.exe /noconsole`, true},
		{"python3", "/home/user/.wine/drive_c/CCP/EVE Frontier/stillness/bin64/exefile.exe", true},
		{"EVE Frontier", "/Applications/EVE Frontier.app/Contents/MacOS/EVE Frontier", true},
		{"firefox", "/usr/bin/firefox", false},
		{"bash", "grep exefile.exe.bak /tmp/foo", false},
	}
	for _, tc := range cases {
		if got := matchesClientProcess(tc.comm, tc.cmdline); got != tc.want {
			t.Errorf("matchesClientProcess(%q, %q) = %v, want %v", tc.comm, tc.cmdline, got, tc.want)
		}
	}
}
