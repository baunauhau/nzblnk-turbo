package p2p

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseConfig(t *testing.T) {
	c, err := ParseConfig(map[string]string{"listen": "127.0.0.1:8091", "peers": "10.0.0.2:8091, [::1]:8091", "key": "0123456789abcdef", "name": "box"})
	if err != nil || !c.On() || c.Listen != "127.0.0.1:8091" || !reflect.DeepEqual(c.Peers, []string{"10.0.0.2:8091", "[::1]:8091"}) ||
		c.Name != "box" || !c.TakeDates || c.Parallel != DefaultParallel {
		t.Fatalf("%+v %v", c, err)
	}
	for _, bad := range []map[string]string{{"listen": "127.0.0.1:8091", "key": "short"}, {"peers": "nohost", "key": "0123456789abcdef"},
		{"listen": "127.0.0.1:8091"}, {"listen": "127.0.0.1:8091", "key": "0123456789abcdef", "take_dates": "maybe"},
		{"listen": "127.0.0.1:8091", "key": "0123456789abcdef", "parallel": "0"}, {"listen": "127.0.0.1:8091", "key": "0123456789abcdef", "parallel": "many"}} {
		if _, err := ParseConfig(bad); err == nil || !strings.Contains(err.Error(), "[network]") {
			t.Fatalf("%v: %v", bad, err)
		}
	}
	if c, err := ParseConfig(map[string]string{"listen": "127.0.0.1:8091", "key": "0123456789abcdef", "take_dates": "false"}); err != nil || c.TakeDates {
		t.Fatalf("take_dates = false: %+v %v", c, err)
	}
	if c, err := ParseConfig(map[string]string{"listen": "127.0.0.1:8091", "key": "0123456789abcdef", "parallel": " 8"}); err != nil || c.Parallel != 8 {
		t.Fatalf("parallel = 8: %+v %v", c, err)
	}
	if c, err := ParseConfig(nil); err != nil || c.On() {
		t.Fatalf("%+v %v", c, err)
	}
}
