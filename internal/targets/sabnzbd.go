package targets

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// SABnzbd adds the NZB to a SABnzbd queue.
type SABnzbd struct {
	Host      string
	Port      int
	SSL       bool
	SkipCheck bool // do not verify the TLS certificate
	APIKey    string
	BasicUser string
	BasicPass string
	BasePath  string // e.g. "sabnzbd" when SABnzbd runs below a path
	Category  string // when the link gives none
	AddPaused bool
	Client    *http.Client // optional, for tests
}

func (s SABnzbd) Name() string { return "SABnzbd" }

func (s SABnzbd) endpoint() string {
	scheme := "http"
	if s.SSL {
		scheme = "https"
	}
	host := s.Host
	if s.Port > 0 {
		host += ":" + strconv.Itoa(s.Port)
	}
	p := strings.Trim(s.BasePath, "/")
	if p != "" {
		p = "/" + p
	}
	return scheme + "://" + host + p + "/api"
}

// Send uploads the NZB (mode=addfile) and returns the queue id.
func (s SABnzbd) Send(ctx context.Context, nzb []byte, m Meta) (string, error) {
	cat := m.Category
	if cat == "" {
		cat = s.Category
	}
	prio := "-100" // default priority
	if s.AddPaused {
		prio = "-2"
	}
	q := url.Values{"mode": {"addfile"}, "output": {"json"}, "apikey": {s.APIKey},
		"nzbname": {m.Title}, "priority": {prio}}
	if cat != "" {
		q.Set("cat", cat)
	}
	if m.Password != "" {
		q.Set("password", m.Password)
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("nzbfile", FileName(m.Title, 200)+".nzb")
	if err == nil {
		_, err = part.Write(nzb)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint()+"?"+q.Encode(), &body)
	if err != nil {
		return "", s.clean(err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	if s.BasicUser != "" {
		req.SetBasicAuth(s.BasicUser, s.BasicPass)
	}
	client := s.Client
	if client == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		if s.SkipCheck {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // the user asked for it
		}
		client = &http.Client{Timeout: 60 * time.Second, Transport: tr}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", s.clean(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("SABnzbd: %s", resp.Status)
	}
	var r struct {
		Status bool     `json:"status"`
		IDs    []string `json:"nzo_ids"`
		Error  string   `json:"error"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", fmt.Errorf("SABnzbd: unexpected answer: %w", err)
	}
	if !r.Status || len(r.IDs) == 0 {
		msg := r.Error
		if msg == "" {
			msg = "not added"
		}
		return "", fmt.Errorf("SABnzbd: %s", msg)
	}
	return r.IDs[0], nil
}

// clean removes the query (API key, password) from URL errors.
func (s SABnzbd) clean(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if u, perr := url.Parse(ue.URL); perr == nil {
			u.RawQuery = ""
			ue.URL = u.String()
		}
	}
	return err
}
