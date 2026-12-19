package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// icecastTarget is what we know of an Icecast mount point from the output URL
// (icecast://source:password@host:8000/mount).
type icecastTarget struct {
	baseURL string // http://host:8000
	mount   string // /mount
}

// parseIcecastURL recognizes an icecast:// URL and extracts the server and the mount point. ok is false for any
// other output (a file, for example): there is then nothing to announce.
func parseIcecastURL(output string) (t icecastTarget, ok bool) {
	u, err := url.Parse(output)
	if err != nil || (u.Scheme != "icecast" && u.Scheme != "icecast+tls") || u.Host == "" || u.Path == "" {
		return t, false
	}
	scheme := "http"
	if u.Scheme == "icecast+tls" {
		scheme = "https"
	}
	return icecastTarget{baseURL: scheme + "://" + u.Host, mount: u.Path}, true
}

// adminClient updates the title displayed by Icecast, through the administration interface.
type adminClient struct {
	target   icecastTarget
	user     string
	password string
	http     *http.Client
}

func newAdminClient(t icecastTarget, user, password string) *adminClient {
	return &adminClient{target: t, user: user, password: password, http: &http.Client{Timeout: 5 * time.Second}}
}

// UpdateSong announces the current title. The sound does not go through here: a failure never interrupts the broadcast.
func (a *adminClient) UpdateSong(ctx context.Context, title string) error {
	q := url.Values{"mount": {a.target.mount}, "mode": {"updinfo"}, "song": {title}}
	req, err := http.NewRequestWithContext(ctx, "GET", a.target.baseURL+"/admin/metadata?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(a.user, a.password)
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("icecast replied %s", resp.Status)
	}
	if !strings.Contains(string(body), "<return>1</return>") { // Icecast replies 200 with <return>0</return> when it refuses
		return fmt.Errorf("icecast refused the title update: %s", strings.TrimSpace(string(body)))
	}
	return nil
}
