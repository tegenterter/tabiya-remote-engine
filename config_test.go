package main

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func configFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "engines.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadConfig(t *testing.T) {
	c, err := readConfig(configFile(t, `{"engines":[{"id":"a1","path":"/x/stockfish","options":[{"name":"SyzygyPath","value":"/Users/me/syzygy"},{"name":"Skill Level","value":"10"}]},{"id":"b-2","path":"/x/lc0","args":["--weights=net.pb.gz"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Engines) != 2 || c.Engines[1].Args[0] != "--weights=net.pb.gz" {
		t.Errorf("got %+v", c)
	}
	if got := c.Engines[0].Options[1].command(); got != "setoption name Skill Level value 10" {
		t.Errorf("command() = %q", got)
	}
	for what, body := range map[string]string{
		"not JSON":             `engines`,
		"no engines":           `{"engines":[]}`,
		"an id with a space":   `{"engines":[{"id":"a b","path":"/x"}]}`,
		"an id twice":          `{"engines":[{"id":"a","path":"/x"},{"id":"a","path":"/y"}]}`,
		"no path":              `{"engines":[{"id":"a","path":""}]}`,
		"a value of two lines": `{"engines":[{"id":"a","path":"/x","options":[{"name":"A","value":"1\nquit"}]}]}`,
		"a name with a space":  `{"engines":[{"id":"a","path":"/x","options":[{"name":" A","value":"1"}]}]}`,
		"an empty name":        `{"engines":[{"id":"a","path":"/x","options":[{"name":"","value":"1"}]}]}`,
	} {
		if _, err := readConfig(configFile(t, body)); err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
}

func TestServesEachEngineWithItsOptions(t *testing.T) {
	body := `while read -r line; do echo "info string got $line"; [ "$line" = uci ] && echo uciok; [ "$line" = quit ] && exit 0; done`
	sf := engine{path: script(t, body), options: []option{{Name: "SyzygyPath", Value: "/Users/me/syzygy"}}}
	lc0 := engine{path: script(t, body)}
	ts := httptest.NewServer(nil)
	defer ts.Close()
	port := ts.Listener.Addr().(*net.TCPAddr).Port
	ts.Config.Handler = &server{engine: sf, engines: map[string]engine{"sf": sf, "lc0": lc0}, origins: []string{"http://localhost:5173"}, port: port}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dial := func(path string) (*websocket.Conn, error) {
		c, _, err := websocket.Dial(ctx, fmt.Sprintf("ws://127.0.0.1:%d%s", port, path), &websocket.DialOptions{HTTPHeader: map[string][]string{"Origin": {"http://localhost:5173"}}})
		return c, err
	}
	const set = "info string got setoption name SyzygyPath value /Users/me/syzygy"
	for path, want := range map[string][]string{
		"/uci":     {"info string got uci", "uciok", set, "info string got isready"},
		"/uci/sf":  {"info string got uci", "uciok", set, "info string got isready"},
		"/uci/lc0": {"info string got uci", "uciok", "info string got isready"},
	} {
		c, err := dial(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		write := func(line string) {
			if err := c.Write(ctx, websocket.MessageText, []byte(line)); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
		}
		write("uci")
		var got []string
		for len(got) < len(want) {
			_, msg, err := c.Read(ctx)
			if err != nil {
				t.Fatalf("%s: %v after %q", path, err, got)
			}
			line := string(msg)
			if strings.HasPrefix(line, "info string tabiya-remote-engine") {
				continue
			}
			got = append(got, line)
			// As the page does: it goes on once it hears uciok. Its own option isn't passed on.
			if line == "uciok" {
				write("setoption name SyzygyPath value /")
				write("isready")
			}
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
		_ = c.CloseNow()
	}
	if c, err := dial("/uci/other"); err == nil {
		_ = c.CloseNow()
		t.Error("/uci/other: connected")
	}
}
