package probe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSystemText(t *testing.T) {
	for in, want := range map[string]string{
		"  Ubuntu 24.04 LTS  ":         "Ubuntu 24.04 LTS",
		"Debian\x00GNU/Linux\r\n12":    "Debian GNU/Linux  12",
		"bad \xff\xfe utf-8":           "bad  utf-8",
		"":                             "",
		strings.Repeat("内核", 30) + "x": strings.Repeat("内核", 21),
	} {
		if got := SystemText(in, MaxSystemText); got != want {
			t.Errorf("SystemText(%q) = %q, want %q", in, got, want)
		}
	}
	// A cut never splits a character.
	if got := SystemText("ab内", 4); got != "ab" {
		t.Fatalf("cut inside a rune: %q", got)
	}
}

func TestOSReleaseName(t *testing.T) {
	for data, want := range map[string]string{
		"NAME=\"Ubuntu\"\nPRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\nVERSION_ID=\"24.04\"\n": "Ubuntu 24.04.1 LTS",
		"PRETTY_NAME='Alpine Linux v3.20'\n":                                          "Alpine Linux v3.20",
		`PRETTY_NAME="Say \"hi\" \$HOME \\ \x"` + "\n":                                `Say "hi" $HOME \ \x`,
		"# PRETTY_NAME=\"commented\"\nNAME=Arch\nVERSION_ID=rolling\n":                "Arch rolling",
		"PRETTY_NAME=\r\nNAME=\"CentOS Stream\"\r\nVERSION_ID=\"9\"\r\n":              "CentOS Stream 9",
		"garbage":                            "",
		"PRETTY_NAME=\"Evil\x1b[31m red\"\n": "Evil [31m red",
	} {
		if got := osReleaseName(data); got != want {
			t.Errorf("osReleaseName(%q) = %q, want %q", data, got, want)
		}
	}
}

func TestCPUModel(t *testing.T) {
	for data, want := range map[string]string{
		"processor : 0\nmodel name : AMD EPYC 7R13\n":                                "AMD EPYC 7R13",
		"processor : 0\nProcessor : ARMv7 Processor rev 5\n":                         "ARMv7 Processor rev 5",
		"processor : 0\nCPU implementer : 0x41\nCPU part : 0xd0c\n\nprocessor : 1\n": "ARM implementer 0x41 / part 0xd0c",
		"processor : 0\nHardware : motherboard\n":                                    "",
	} {
		if got := cpuModel(strings.NewReader(data)); got != want {
			t.Errorf("cpuModel(%q) = %q, want %q", data, got, want)
		}
	}
}

func TestCountProcesses(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"1", "42", "31337", "self", "net", "1a", "sys"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "uptime"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if n, ok := countProcesses(dir); !ok || n != 3 {
		t.Fatalf("got %d %v, want 3", n, ok)
	}
	if _, ok := countProcesses(filepath.Join(dir, "missing")); ok {
		t.Fatal("missing directory counted")
	}
	for name, want := range map[string]bool{"": false, "0": true, "0123": true, "12x": false, "-1": false, "１": false} {
		if numericName(name) != want {
			t.Errorf("numericName(%q) != %v", name, want)
		}
	}
}

func TestMeminfoSwap(t *testing.T) {
	m := parseMeminfo("MemTotal:  1000 kB\nMemAvailable: 400 kB\nSwapTotal: 2048 kB\nSwapFree: 512 kB\n")
	if total, used, ok := m.memory(); !ok || total != 1000*1024 || used != 600*1024 {
		t.Fatal("memory", total, used, ok)
	}
	if total, used, ok := m.swap(); !ok || total != 2048*1024 || used != 1536*1024 {
		t.Fatal("swap", total, used, ok)
	}
	// No swap configured is a valid reading of zero.
	if total, used, ok := parseMeminfo("SwapTotal: 0 kB\nSwapFree: 0 kB\n").swap(); !ok || total != 0 || used != 0 {
		t.Fatal("no swap", total, used, ok)
	}
	for _, data := range []string{"SwapTotal: 10 kB\n", "SwapTotal: 10 kB\nSwapFree: 11 kB\n", "SwapTotal: -1 kB\nSwapFree: 0 kB\n", "SwapTotal: 99999999999999999 kB\nSwapFree: 0 kB\n"} {
		if _, _, ok := parseMeminfo(data).swap(); ok {
			t.Errorf("invalid swap accepted: %q", data)
		}
	}
}
