package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

const appName = "tarxiv"

// Paths are the on-disk locations used by tarxiv (REQUIREMENTS §3).
type Paths struct {
	ConfigFile string // $XDG_CONFIG_HOME/tarxiv/config.yml
	DataDir    string // $XDG_DATA_HOME/tarxiv
	DB         string // $XDG_DATA_HOME/tarxiv/tarxiv.db
	CacheDir   string // $XDG_CACHE_HOME/tarxiv
	PDFDir     string // $XDG_CACHE_HOME/tarxiv/pdf
	TextDir    string // $XDG_CACHE_HOME/tarxiv/text
	StateDir   string // $XDG_STATE_HOME/tarxiv
	LogFile    string // $XDG_STATE_HOME/tarxiv/tarxiv.log
}

// ResolvePaths computes Paths from XDG environment variables, falling back
// to the XDG defaults under home. getenv is usually os.Getenv. Relative XDG
// values are ignored, as the XDG spec requires.
func ResolvePaths(getenv func(string) string, home string) (Paths, error) {
	dir := func(env, fallback string) (string, error) {
		if v := getenv(env); v != "" && filepath.IsAbs(v) {
			return filepath.Join(v, appName), nil
		}
		if home == "" {
			return "", fmt.Errorf("cannot resolve %s: home directory unknown", env)
		}
		return filepath.Join(home, fallback, appName), nil
	}
	var errs []error
	must := func(env, fallback string) string {
		d, err := dir(env, fallback)
		errs = append(errs, err)
		return d
	}
	cfgDir := must("XDG_CONFIG_HOME", ".config")
	dataDir := must("XDG_DATA_HOME", filepath.Join(".local", "share"))
	cacheDir := must("XDG_CACHE_HOME", ".cache")
	stateDir := must("XDG_STATE_HOME", filepath.Join(".local", "state"))
	if err := errors.Join(errs...); err != nil {
		return Paths{}, err
	}
	return Paths{
		ConfigFile: filepath.Join(cfgDir, "config.yml"),
		DataDir:    dataDir,
		DB:         filepath.Join(dataDir, "tarxiv.db"),
		CacheDir:   cacheDir,
		PDFDir:     filepath.Join(cacheDir, "pdf"),
		TextDir:    filepath.Join(cacheDir, "text"),
		StateDir:   stateDir,
		LogFile:    filepath.Join(stateDir, "tarxiv.log"),
	}, nil
}

// DefaultPaths resolves Paths from the process environment.
func DefaultPaths() (Paths, error) {
	home, _ := os.UserHomeDir() // empty home is reported by ResolvePaths when needed
	return ResolvePaths(os.Getenv, home)
}

// EnsureDirs creates all data, cache and state directories.
func (p Paths) EnsureDirs() error {
	for _, d := range []string{filepath.Dir(p.ConfigFile), p.DataDir, p.PDFDir, p.TextDir, p.StateDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
	}
	return nil
}

// PDFPath returns the cache path of a paper PDF: <pdf>/<id>v<N>.pdf.
func (p Paths) PDFPath(id string, version int) string {
	return filepath.Join(p.PDFDir, fileStem(id, version)+".pdf")
}

// TextPath returns the cache path of extracted text: <text>/<id>v<N>.txt.
func (p Paths) TextPath(id string, version int) string {
	return filepath.Join(p.TextDir, fileStem(id, version)+".txt")
}

// fileStem makes old-style ids such as "hep-th/9901001" safe as file names.
func fileStem(id string, version int) string {
	safe := []byte(id)
	for i, c := range safe {
		if c == '/' || c == filepath.Separator {
			safe[i] = '_'
		}
	}
	return string(safe) + "v" + strconv.Itoa(version)
}
