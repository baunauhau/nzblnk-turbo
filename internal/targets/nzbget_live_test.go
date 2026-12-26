package targets

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestNZBGetLive sends a small NZB (a new one each time: NZBGet drops a copy of an NZB that
// is still queued) to a real NZBGet and reads it back from the queue.
// Only with NZBLNK_NZBGET=host:port:user:password (for example a container:
// docker run -p 127.0.0.1:16789:6789 lscr.io/linuxserver/nzbget).
func TestNZBGetLive(t *testing.T) {
	spec := os.Getenv("NZBLNK_NZBGET")
	if spec == "" {
		t.Skip("NZBLNK_NZBGET not set")
	}
	f := strings.SplitN(spec, ":", 4)
	if len(f) != 4 {
		t.Fatal("NZBLNK_NZBGET: host:port:user:password")
	}
	port, _ := strconv.Atoi(f[1])
	n := NZBGet{Host: f[0], Port: port, User: f[2], Pass: f[3], Category: "nzblnk-test", AddPaused: true, Priority: 50}
	nzb := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE nzb PUBLIC "-//newzBin//DTD NZB 1.1//EN" "http://www.newzbin.com/DTD/nzb/nzb-1.1.dtd">
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">
 <file poster="t@example.com" date="1700000000" subject="Live Test [1/1] - &quot;live.bin&quot; yEnc (1/1)">
  <groups><group>alt.binaries.test</group></groups>
  <segments><segment bytes="1000" number="1">live-test-` + strconv.FormatInt(time.Now().UnixNano(), 36) + `@example.com</segment></segments>
 </file>
</nzb>`
	id, err := n.Send(context.Background(), []byte(nzb), Meta{Title: "Live: Test", Password: "pw-live-1"})
	if err != nil {
		t.Fatal(err)
	}
	// read it back: listgroups
	req, _ := http.NewRequest(http.MethodGet, n.endpoint()+"/listgroups", nil)
	req.SetBasicAuth(n.User, n.Pass)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var r struct {
		Result []struct {
			NZBID       int
			NZBName     string
			Category    string
			Status      string
			MaxPriority int
			Parameters  []struct{ Name, Value string }
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		t.Fatal(err)
	}
	for _, g := range r.Result {
		if strconv.Itoa(g.NZBID) != id {
			continue
		}
		pw := ""
		for _, p := range g.Parameters {
			if strings.EqualFold(p.Name, "*unpack:password") { // the NZB's own password meta: *Unpack:Password
				pw = p.Value
			}
		}
		t.Logf("queued: id %d, name %q, category %q, status %s, priority %d, password %q", g.NZBID, g.NZBName, g.Category,
			g.Status, g.MaxPriority, pw)
		if g.NZBName != "Live_ Test" || g.Category != "nzblnk-test" || !strings.Contains(g.Status, "PAUSED") ||
			g.MaxPriority != 50 || pw != "pw-live-1" {
			t.Fatal("queued with the wrong settings")
		}
		return
	}
	t.Fatalf("id %s not in the queue", id)
}
