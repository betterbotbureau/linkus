package node

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ConfigFileName is the config file a node reads from its data directory
// when no --config / LINKNODE_CONFIG names one.
const ConfigFileName = "linknode.conf"

// maxConfigFile bounds what the parser reads; a real config is a few
// hundred bytes.
const maxConfigFile = 64 << 10

// ConfigKeys are the settings a config file may hold: the run flags, by
// the same names. Each also has an environment variable, LINKNODE_ plus
// the upper-cased key with '-' as '_'.
var ConfigKeys = []string{
	"server", "data-dir", "public-dir", "preview-addr", "stun", "portmap",
}

// ConfigEnv returns the environment variable for a config key.
func ConfigEnv(key string) string {
	return "LINKNODE_" + strings.ToUpper(strings.ReplaceAll(key, "-", "_"))
}

// ConfigEntry is one setting from a config file.
type ConfigEntry struct {
	Key, Value string
	Line       int
}

// ParseConfigFile reads `key = value` lines. Blank lines and lines
// starting with '#' are ignored; one pair of surrounding double quotes is
// stripped from a value, so paths with spaces may be quoted. Unknown and
// repeated keys are errors — a misspelled setting must not be silently
// ignored on a headless device.
func ParseConfigFile(r io.Reader) ([]ConfigEntry, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxConfigFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxConfigFile {
		return nil, fmt.Errorf("config file larger than %d KB", maxConfigFile>>10)
	}
	known := make(map[string]bool, len(ConfigKeys))
	for _, k := range ConfigKeys {
		known[k] = true
	}
	seen := map[string]int{}
	var out []ConfigEntry
	sc := bufio.NewScanner(bytes.NewReader(data))
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if n == 1 {
			line = strings.TrimPrefix(line, "\uFEFF") // Notepad's UTF-8 BOM
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: expected key = value", n)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}
		if !known[key] {
			return nil, fmt.Errorf("line %d: unknown setting %q (known: %s)", n, key, strings.Join(ConfigKeys, ", "))
		}
		if prev, dup := seen[key]; dup {
			return nil, fmt.Errorf("line %d: %q already set on line %d", n, key, prev)
		}
		if value == "" {
			return nil, fmt.Errorf("line %d: %q has no value", n, key)
		}
		seen[key] = n
		out = append(out, ConfigEntry{Key: key, Value: value, Line: n})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ApplyConfigFile loads path and sets each of its settings on fs, unless
// the same setting was given as a flag or through its environment
// variable: flags win over the environment, which wins over the file.
// fromDataDir marks a file found in the data directory, which cannot
// move the data directory itself.
func ApplyConfigFile(fs *flag.FlagSet, path string, fromDataDir bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	entries, err := ParseConfigFile(f)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	explicit := map[string]bool{}
	fs.Visit(func(fl *flag.Flag) { explicit[fl.Name] = true })
	for _, e := range entries {
		if e.Key == "data-dir" && fromDataDir {
			return fmt.Errorf("%s line %d: data-dir cannot be set in the config file inside the settings folder; pass the file with --config instead", path, e.Line)
		}
		if explicit[e.Key] || os.Getenv(ConfigEnv(e.Key)) != "" {
			continue
		}
		if e.Key == "public-dir" || e.Key == "data-dir" {
			e.Value = expandHome(e.Value)
		}
		if err := fs.Set(e.Key, e.Value); err != nil {
			return fmt.Errorf("%s line %d: %s: %w", path, e.Line, e.Key, err)
		}
	}
	return nil
}

// expandHome turns a leading ~/ into the home directory: config files are
// written by hand, and shells are not there to expand it.
func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~"))
}

// DefaultDataDir is the settings folder used when none is configured:
// ~/Link/Settings, next to the website folder ~/Link/Public, so
// everything that is the owner's Link lives in one place they can find.
func DefaultDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return LinkFolder(home, "Settings"), nil
}

// LinkFolder is ~/Link/<name>.
func LinkFolder(home, name string) string {
	return filepath.Join(home, "Link", name)
}
