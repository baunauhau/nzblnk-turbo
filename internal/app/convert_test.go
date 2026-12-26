package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/logging"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// The old header index is imported into the tiles once; later starts leave it alone.
func TestConvertHeaderIndex(t *testing.T) {
	cache := t.TempDir()
	hx := index.NewHeaderIndex(filepath.Join(cache, "headers"), "news.example.com", 0)
	add, flush := hx.Collect("alt.binaries.test")
	add(15_000_000, []byte(`Garden.Photos.2016 [1/2] - "garden.photos.2016.part1.rar" yEnc (1/9)`))
	add(15_000_100, []byte(`Garden.Photos.2016 [2/2] - "garden.photos.2016.part2.rar" yEnc (1/9)`))
	if err := flush(); err != nil {
		t.Fatal(err)
	}
	index.NewDateCache(filepath.Join(cache, "dates"), "news.example.com").Add("alt.binaries.test", []search.DatePoint{
		{Article: 10_000_000, Date: time.Date(2016, 8, 1, 0, 0, 0, 0, time.UTC)},
		{Article: 20_000_000, Date: time.Date(2016, 8, 3, 0, 0, 0, 0, time.UTC)}})
	st := tiles.NewStore(filepath.Join(cache, "tiles"))
	convertHeaderIndex(cache, st, logging.Discard())
	seen := st.Seen("Garden.Photos.2016", nil)
	if len(seen) != 1 || !seen[0].Weak || seen[0].Time.Format("2006-01-02") != "2016-08-02" {
		t.Fatalf("%+v", seen)
	}
	if _, err := os.Stat(filepath.Join(cache, "headers", "CONVERTED-TO-TILES")); err != nil {
		t.Fatal("no marker")
	}
	// converted once: removing the tiles shows it is not imported again
	os.RemoveAll(filepath.Join(cache, "tiles"))
	convertHeaderIndex(cache, st, logging.Discard())
	if len(st.Seen("Garden.Photos.2016", nil)) != 0 {
		t.Fatal("imported again")
	}
}
