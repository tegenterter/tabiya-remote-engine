package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
)

// config is what -config reads: the engines a program that runs the helper
// (the Tabiya desktop app) wants served, each at /uci/<id>, the first also at
// /uci, with the options the helper sets on each once it says uciok. The file
// is the user's own settings, written by that program on their computer, so
// its options may be any the engine has (SyzygyPath, say); a page still sets
// only Threads, Hash and MultiPV (see allowed).
//
//	{"engines": [{"id": "a1", "path": "/opt/homebrew/bin/stockfish", "options": [{"name": "SyzygyPath", "value": "/Users/me/syzygy"}]}]}
type config struct {
	Engines []configEngine `json:"engines"`
}

type configEngine struct {
	ID      string   `json:"id"`
	Path    string   `json:"path"`
	Args    []string `json:"args,omitempty"`
	Options []option `json:"options,omitempty"`
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// command is the UCI command that sets it.
func (o option) command() string {
	return "setoption name " + o.Name + " value " + o.Value
}

// clean is a single line of text: no control characters, so it can't add a command of its own.
func clean(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func readConfig(path string) (config, error) {
	var c config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s isn't a helper configuration: %v", path, err)
	}
	if len(c.Engines) == 0 {
		return c, fmt.Errorf("%s lists no engine", path)
	}
	seen := map[string]bool{}
	for _, e := range c.Engines {
		if !idPattern.MatchString(e.ID) || seen[e.ID] {
			return c, fmt.Errorf("%s: %q isn't an engine id (letters, digits, - and _, each once)", path, e.ID)
		}
		seen[e.ID] = true
		if e.Path == "" {
			return c, fmt.Errorf("%s: engine %s has no path", path, e.ID)
		}
		for _, o := range e.Options {
			name := strings.TrimSpace(o.Name)
			if name == "" || name != o.Name || !clean(o.Name) || !clean(o.Value) || strings.Contains(o.Name, " value ") {
				return c, fmt.Errorf("%s: engine %s has an option that can't be set: %q", path, e.ID, o.Name)
			}
		}
	}
	return c, nil
}

// serveConfig serves the engines of a -config file: each one that answers as
// a UCI engine, at /uci/<id>; the first of those also at /uci. One that
// doesn't is left out, the status line saying why; with none, the helper fails.
func serveConfig(path string, port int, extra origins, jsonMode bool) {
	failure = "bad_config"
	c, err := readConfig(path)
	if err != nil {
		fatal("%v", err)
	}
	statuses := make([]engineStatus, len(c.Engines))
	engines := make([]engine, len(c.Engines))
	var wg sync.WaitGroup
	for i, ce := range c.Engines {
		engines[i] = engine{path: ce.Path, args: ce.Args, options: ce.Options}
		wg.Add(1)
		go func() {
			defer wg.Done()
			name, err := engines[i].probe()
			statuses[i] = engineStatus{ID: ce.ID, Name: name}
			if err != nil {
				statuses[i] = engineStatus{ID: ce.ID, Error: fmt.Sprintf("%s doesn't answer as a UCI engine: %v", ce.Path, err)}
			}
		}()
	}
	wg.Wait()
	s := &server{engines: map[string]engine{}, origins: append(append([]string{}, defaultOrigins...), extra...), port: port}
	first := ""
	for i, st := range statuses {
		if st.Error != "" {
			log.Print(st.Error)
			continue
		}
		s.engines[st.ID] = engines[i]
		if first == "" {
			first = st.Name
			s.engine = engines[i]
		}
	}
	if first == "" {
		failure = "engine_failed"
		if jsonMode {
			report(status{Error: statuses[0].Error, Code: failure, Engines: statuses})
			os.Exit(1)
		}
		fatal("%s", statuses[0].Error)
	}
	listen(s, jsonMode, status{Ready: true, Version: Version, Engine: first, Port: port, Cores: runtime.NumCPU(), Engines: statuses}, first)
}
