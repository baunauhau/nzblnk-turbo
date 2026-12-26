package targets

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Lister is a target that knows its categories (to offer them for a choice by hand).
type Lister interface {
	Categories(ctx context.Context) ([]string, error)
}

// Categories asks SABnzbd for its categories (without "*", its default).
func (s SABnzbd) Categories(ctx context.Context) ([]string, error) {
	q := url.Values{"mode": {"get_cats"}, "output": {"json"}, "apikey": {s.APIKey}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint()+"?"+q.Encode(), nil)
	if err != nil {
		return nil, s.clean(err)
	}
	if s.BasicUser != "" {
		req.SetBasicAuth(s.BasicUser, s.BasicPass)
	}
	raw, err := readAnswer(httpClient(s.Client, s.SkipCheck), req)
	if err != nil {
		return nil, fmt.Errorf("SABnzbd: %w", s.clean(err))
	}
	var r struct {
		Categories []string `json:"categories"`
		Error      string   `json:"error"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("SABnzbd: unexpected answer: %w", err)
	}
	if r.Error != "" {
		return nil, fmt.Errorf("SABnzbd: %s", r.Error)
	}
	var out []string
	for _, c := range r.Categories {
		if c != "*" && c != "" {
			out = append(out, c)
		}
	}
	return out, nil
}

var reNZBGetCategory = regexp.MustCompile(`(?i)^Category(\d+)\.Name$`)

// Categories reads the categories of NZBGet from its settings (CategoryN.Name), in their
// order.
func (n NZBGet) Categories(ctx context.Context) ([]string, error) {
	body, _ := json.Marshal(map[string]any{"version": "1.1", "id": 1, "method": "config", "params": []any{}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.endpoint(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if n.User != "" || n.Pass != "" {
		req.SetBasicAuth(n.User, n.Pass)
	}
	raw, err := readAnswer(httpClient(n.Client, n.SkipCheck), req)
	if err != nil {
		if strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "403") {
			return nil, fmt.Errorf("NZBGet: %v: check username and password in [nzbget]", err)
		}
		return nil, fmt.Errorf("NZBGet: %w", err)
	}
	var r struct {
		Result []struct {
			Name  string `json:"Name"`
			Value string `json:"Value"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("NZBGet: unexpected answer: %w", err)
	}
	if r.Error != nil {
		return nil, fmt.Errorf("NZBGet: %s", r.Error.Message)
	}
	type cat struct {
		n    int
		name string
	}
	var cats []cat
	for _, o := range r.Result {
		if m := reNZBGetCategory.FindStringSubmatch(o.Name); m != nil && strings.TrimSpace(o.Value) != "" {
			i, _ := strconv.Atoi(m[1])
			cats = append(cats, cat{i, strings.TrimSpace(o.Value)})
		}
	}
	sort.Slice(cats, func(i, j int) bool { return cats[i].n < cats[j].n })
	var out []string
	for _, c := range cats {
		out = append(out, c.name)
	}
	return out, nil
}

// Categories of the folder target: its sub-folders (with category_folder; without, a
// category has no effect, so there is nothing to choose).
func (f Folder) Categories(context.Context) ([]string, error) {
	if !f.CategoryFolder {
		return nil, fmt.Errorf("category_folder is off under [folder]: a category has no effect")
	}
	entries, err := os.ReadDir(f.Path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

func readAnswer(c *http.Client, req *http.Request) ([]byte, error) {
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", resp.Status)
	}
	return raw, nil
}
