package probe

import (
	"bufio"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxSystemText bounds the machine descriptions a probe carries.
const MaxSystemText = 128

// SystemText makes a reported description safe to store and show: valid
// UTF-8 without control characters, trimmed, at most limit bytes.
func SystemText(v string, limit int) string {
	if !utf8.ValidString(v) {
		v = strings.ToValidUTF8(v, "")
	}
	if strings.IndexFunc(v, unicode.IsControl) >= 0 {
		v = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, v)
	}
	v = strings.TrimSpace(v)
	if len(v) > limit {
		end := limit
		for end > 0 && !utf8.RuneStart(v[end]) {
			end--
		}
		v = strings.TrimSpace(v[:end])
	}
	return v
}

// cpuModel reads the reported model from Linux cpuinfo. Some ARM64 kernels
// only expose the implementer and part IDs identifying the processor.
func cpuModel(r io.Reader) string {
	var description, implementer, part string
	scanner := bufio.NewScanner(io.LimitReader(r, 64<<10))
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), ":")
		if !ok {
			if implementer != "" && part != "" {
				break
			}
			continue
		}
		value = SystemText(value, MaxSystemText)
		switch strings.TrimSpace(key) {
		case "model name":
			if value != "" {
				return value
			}
		case "Processor":
			if !numericName(value) {
				description = value
			}
		case "CPU implementer":
			implementer = value
		case "CPU part":
			part = value
		}
	}
	if description != "" {
		return description
	}
	if implementer != "" && part != "" {
		return SystemText("ARM implementer "+implementer+" / part "+part, MaxSystemText)
	}
	return ""
}

// osReleaseName names the distribution from an os-release(5) file:
// PRETTY_NAME, else NAME and VERSION_ID.
func osReleaseName(data string) string {
	values := map[string]string{}
	for _, line := range strings.Split(data, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && key != "" && !strings.HasPrefix(key, "#") {
			values[key] = osReleaseValue(value)
		}
	}
	name := values["PRETTY_NAME"]
	if strings.TrimSpace(name) == "" {
		name = values["NAME"] + " " + values["VERSION_ID"]
	}
	return SystemText(name, MaxSystemText)
}

// osReleaseValue unquotes a shell-style os-release value.
func osReleaseValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) < 2 || (v[0] != '"' && v[0] != '\'') || v[len(v)-1] != v[0] {
		return v
	}
	quote, v := v[0], v[1:len(v)-1]
	if quote == '\'' || !strings.Contains(v, `\`) {
		return v
	}
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] == '\\' && i+1 < len(v) && strings.IndexByte("\\$\"`", v[i+1]) >= 0 {
			i++
		}
		b.WriteByte(v[i])
	}
	return b.String()
}

// countProcesses counts the numeric entries of a procfs directory: one per
// process (threads are not listed). Names are read in batches, so a busy
// machine does not need one large allocation.
func countProcesses(dir string) (int64, bool) {
	f, err := os.Open(dir)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	var n int64
	for {
		names, err := f.Readdirnames(512)
		for _, name := range names {
			if numericName(name) {
				n++
			}
		}
		if err == io.EOF {
			return n, true
		}
		if err != nil {
			return n, false
		}
	}
}

func numericName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

// meminfo holds /proc/meminfo values in bytes by field name.
type meminfo map[string]int64

func parseMeminfo(data string) meminfo {
	values := meminfo{}
	for _, line := range strings.Split(data, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 {
			n, e := strconv.ParseInt(f[1], 10, 64)
			if e == nil && n >= 0 && n <= math.MaxInt64/1024 {
				values[strings.TrimSuffix(f[0], ":")] = n * 1024
			}
		}
	}
	return values
}

// memory reports total and used memory; available memory counts as free.
func (m meminfo) memory() (total, used int64, ok bool) {
	total = m["MemTotal"]
	avail, ok := m["MemAvailable"]
	return total, max(int64(0), total-avail), ok && total > 0 && avail <= total
}

// swap reports total and used swap space. A machine without swap has a
// total of zero.
func (m meminfo) swap() (total, used int64, ok bool) {
	total, hasTotal := m["SwapTotal"]
	free, hasFree := m["SwapFree"]
	if !hasTotal || !hasFree || free > total {
		return 0, 0, false
	}
	return total, total - free, true
}
