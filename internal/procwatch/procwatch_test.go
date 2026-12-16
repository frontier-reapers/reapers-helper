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
		{"", "/Applications/EVE Frontier.app/Contents/MacOS/EVE Frontier --arg", true},
		{"firefox", "/usr/bin/firefox", false},
		{"bash", "grep exefile.exe.bak /tmp/foo", false},
	}
	for _, tc := range cases {
		if got := matchesClientProcess(tc.comm, tc.cmdline); got != tc.want {
			t.Errorf("matchesClientProcess(%q, %q) = %v, want %v", tc.comm, tc.cmdline, got, tc.want)
		}
	}
}

func TestExtractClientExePath(t *testing.T) {
	cases := []struct {
		name    string
		comm    string
		cmdline string
		exeLink string
		want    string
	}{
		{
			name:    "windows drive path with spaces in cmdline",
			comm:    "wine64-preloader",
			cmdline: `D:\Games\CCP\EVE Frontier\stillness\bin64\exefile.exe /noconsole`,
			want:    `D:\Games\CCP\EVE Frontier\stillness\bin64\exefile.exe`,
		},
		{
			name:    "linux wine path with spaces",
			comm:    "exefile.exe",
			cmdline: `/home/user/.wine/drive_c/CCP/EVE Frontier/stillness/bin64/exefile.exe /noconsole`,
			exeLink: "/usr/bin/wine64-preloader",
			want:    `/home/user/.wine/drive_c/CCP/EVE Frontier/stillness/bin64/exefile.exe`,
		},
		{
			name:    "wsl mnt path",
			comm:    "exefile.exe",
			cmdline: `/mnt/d/Games/CCP/EVE Frontier/liminality/bin64/exefile.exe`,
			want:    `/mnt/d/Games/CCP/EVE Frontier/liminality/bin64/exefile.exe`,
		},
		{
			name:    "macos app bundle path",
			cmdline: `/Applications/EVE Frontier.app/Contents/MacOS/EVE Frontier --server=stillness`,
			want:    `/Applications/EVE Frontier.app/Contents/MacOS/EVE Frontier`,
		},
		{
			name:    "exeLink fallback when target exe",
			comm:    "EVE Frontier",
			exeLink: "/Users/pilot/Library/Application Support/EVE Frontier/stillness/bin64/EVE Frontier",
			want:    "/Users/pilot/Library/Application Support/EVE Frontier/stillness/bin64/EVE Frontier",
		},
		{
			name:    "non-matching process",
			comm:    "firefox",
			cmdline: "/usr/bin/firefox",
			exeLink: "/usr/bin/firefox",
			want:    "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractClientExePath(tc.comm, tc.cmdline, tc.exeLink); got != tc.want {
				t.Errorf("extractClientExePath(%q, %q, %q) = %q, want %q", tc.comm, tc.cmdline, tc.exeLink, got, tc.want)
			}
		})
	}
}
